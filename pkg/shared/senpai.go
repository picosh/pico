package shared

import (
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"git.sr.ht/~delthas/senpai"
	"github.com/containerd/console"
	"github.com/google/uuid"
	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/pssh"
	"go.rockorager.dev/vaxis"
)

type consoleData struct {
	data []byte
	err  error
}

type VConsole struct {
	Session *pssh.SSHServerConnSession
	pty     *pssh.Pty

	sizeEnableOnce sync.Once

	windowMu      sync.Mutex
	currentWindow pssh.Window

	readReq  chan []byte
	dataChan chan consoleData

	wg sync.WaitGroup
}

func (v *VConsole) Read(p []byte) (int, error) {
	v.wg.Add(1)
	defer v.wg.Done()
	tot := 0

	if len(v.readReq) == 0 {
		select {
		case v.readReq <- make([]byte, len(p)):
		case <-v.Session.Context().Done():
			return 0, v.Session.Context().Err()
		}
	}

	v.sizeEnableOnce.Do(func() {
		tot += copy(p, []byte("\x1b[?2048h"))
		v.windowMu.Lock()
		select {
		case v.dataChan <- consoleData{fmt.Appendf(nil, "\x1b[48;%d;%d;%d;%dt", v.currentWindow.Height, v.currentWindow.Width, v.currentWindow.HeightPixels, v.currentWindow.WidthPixels), nil}:
		case <-v.Session.Context().Done():
			v.windowMu.Unlock()
			return
		}
		v.windowMu.Unlock()
		select {
		case v.dataChan <- consoleData{[]byte("\x1b[?1;0c"), nil}:
		case <-v.Session.Context().Done():
			return
		}
	})

	if tot > 0 {
		return tot, nil
	}

	select {
	case data := <-v.dataChan:
		tot += copy(p, data.data)
		return tot, data.err
	case <-v.Session.Context().Done():
		return 0, v.Session.Context().Err()
	}
}

func (v *VConsole) Resize(winSize console.WinSize) error {
	return v.pty.Resize(int(winSize.Height), int(winSize.Width))
}

func (v *VConsole) ResizeFrom(c console.Console) error {
	s, err := c.Size()
	if err != nil {
		return err
	}

	return v.Resize(s)
}

func (v *VConsole) SetRaw() error {
	return nil
}

func (v *VConsole) DisableEcho() error {
	return nil
}

func (v *VConsole) Reset() error {
	_, err := v.Session.Write([]byte("\033[?25h\033[0 q\033[34h\033[?25h\033[39;49m\033[m^O\033[H\033[J\033[?1049l\033[?1l\033>\033[?1000l\033[?1002l\033[?1003l\033[?1006l\033[?2004l"))
	return err
}

func (v *VConsole) Size() (int, int, int, int, error) {
	v.windowMu.Lock()
	defer v.windowMu.Unlock()
	return v.currentWindow.Height, v.currentWindow.Width, v.currentWindow.HeightPixels, v.currentWindow.WidthPixels, nil
}

func (v *VConsole) Fd() uintptr {
	return 0
}

func (v *VConsole) Name() string {
	return v.pty.Name()
}

func (v *VConsole) Close() error {
	err := v.Session.Close()
	v.wg.Wait()
	close(v.readReq)
	close(v.dataChan)
	return err
}

func (v *VConsole) Write(p []byte) (int, error) {
	return v.Session.Write(p)
}

func NewVConsole(sesh *pssh.SSHServerConnSession) (*VConsole, error) {
	pty, win, ok := sesh.Pty()
	if !ok {
		return nil, fmt.Errorf("PTY not found")
	}

	vty := &VConsole{
		pty:           pty,
		Session:       sesh,
		currentWindow: pty.Window,
		readReq:       make(chan []byte, 100),
		dataChan:      make(chan consoleData, 100),
	}

	vty.wg.Add(2)

	go func() {
		defer vty.wg.Done()
		for {
			select {
			case <-sesh.Context().Done():
				return
			case data := <-vty.readReq:
				n, err := vty.Session.Read(data)
				select {
				case vty.dataChan <- consoleData{data[:n], err}:
				case <-sesh.Context().Done():
					return
				}
			}
		}
	}()

	go func() {
		defer vty.wg.Done()
		for {
			select {
			case <-sesh.Context().Done():
				return
			case w := <-win:
				vty.windowMu.Lock()
				vty.currentWindow = w
				vty.windowMu.Unlock()
				select {
				case vty.dataChan <- consoleData{fmt.Appendf(nil, "\x1b[48;%d;%d;%d;%dt", w.Height, w.Width, w.HeightPixels, w.WidthPixels), nil}:
				case <-sesh.Context().Done():
					return
				}
			}
		}
	}()

	return vty, nil
}

// senpaiAddr is the IRC bouncer chat connects to.
var senpaiAddr = "irc.pico.sh:6697"

func NewSenpaiApp(sesh *pssh.SSHServerConnSession, username, pass string) (*senpai.App, error) {
	vty, err := NewVConsole(sesh)
	if err != nil {
		slog.Error("PTY not found")
		return nil, err
	}

	senpaiCfg := senpai.Defaults()
	senpaiCfg.TLS = true
	senpaiCfg.Addr = senpaiAddr
	senpaiCfg.Nick = username
	senpaiCfg.Password = &pass
	senpaiCfg.WithConsole = vty

	app, err := senpai.NewApp(senpaiCfg)
	return app, err
}

var _ vaxis.Console = (*VConsole)(nil)

func RunSenpai(sesh *pssh.SSHServerConnSession, dbpool db.TokenDB, user *db.User) error {
	const tokenLifetime = 7 * 24 * time.Hour
	id, pass, err := dbpool.InsertTemporaryToken(user.ID, "pico-chat-"+uuid.NewString(), time.Now().Add(tokenLifetime))
	if err != nil {
		return err
	}
	defer func() {
		if err := dbpool.RemoveToken(id); err != nil {
			pssh.GetLogger(sesh).Warn("could not remove chat token", "err", err)
		}
	}()

	app, err := NewSenpaiApp(sesh, user.Name, pass)
	if err != nil {
		return err
	}
	// senpai only stops on /quit or Close, and vaxis doesn't report a client
	// that hangs up, so close it when the session ends the way senpai's own
	// SIGHUP handler does.
	var closeOnce sync.Once
	closeApp := func() { closeOnce.Do(app.Close) }
	defer closeApp()
	done := make(chan struct{})
	defer close(done)
	go func() {
		// Close runs alongside senpai's event loop, and a panic here would
		// take down every session on the server.
		defer func() {
			if r := recover(); r != nil {
				pssh.GetLogger(sesh).Error("senpai close panic", "err", r, "stack", string(debug.Stack()))
			}
		}()
		select {
		case <-sesh.Context().Done():
			closeApp()
		case <-done:
		}
	}()

	app.Run()
	return nil
}
