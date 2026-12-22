package prose

import (
	"encoding/xml"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/db/stub"
	"github.com/picosh/pico/pkg/postfs"
	"github.com/picosh/pico/pkg/shared/router"
	"github.com/picosh/pico/pkg/storage"
)

type feedPostsDB struct {
	*stub.PostsDB
	post *db.Post
}

func (f *feedPostsDB) FindPostsByUser(*db.Pager, string, string) (*db.Paginate[*db.Post], error) {
	return &db.Paginate[*db.Post]{Data: []*db.Post{f.post}}, nil
}

func (f *feedPostsDB) FindPopularPosts() ([]*db.Post, error) {
	return []*db.Post{f.post}, nil
}

func TestFeedsRenderPlainCodeBlocks(t *testing.T) {
	t.Chdir("../../..")
	logger := slog.New(slog.DiscardHandler)
	cfg := &Config{Domain: "prose.test", Protocol: "https", Space: "prose", Logger: logger}
	now := time.Now()
	user := &db.User{ID: "user-1", Name: "tester", CreatedAt: &now}
	posts := stub.NewPostsDB(logger, user)
	footer := postfs.NewPost("_footer.md", []byte("```sh\necho footer\n```\n"))
	footer.UserID, footer.Space = user.ID, cfg.Space
	if _, err := posts.InsertPost(footer); err != nil {
		t.Fatal(err)
	}
	post := postfs.NewPost("example.md", []byte("```sh {linenos=true}\n  echo a\necho '<b>'\n```\n"))
	post.Username, post.PublishAt = user.Name, &now
	web := &webRouter{cfg: cfg, db: &feedPostsDB{PostsDB: posts, post: post}}
	handler := router.NewHostRouter(cfg.Domain, cfg.Space, web.mainMux(), web.sitesMux())
	wantPost := "<pre><code class=\"language-sh\">  echo a\necho &#39;&lt;b&gt;&#39;\n</code></pre>"
	wantFooter := "<pre><code class=\"language-sh\">echo footer\n</code></pre>"
	for _, host := range []string{cfg.Domain, user.Name + "." + cfg.Domain} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "https://"+host+"/rss", nil))
		if res.Code != http.StatusOK {
			t.Fatalf("%s feed = %d %q", host, res.Code, res.Body.String())
		}
		var feed struct {
			Contents []string `xml:"entry>content"`
		}
		if err := xml.Unmarshal(res.Body.Bytes(), &feed); err != nil {
			t.Fatal(err)
		}
		if len(feed.Contents) != 1 || !strings.Contains(feed.Contents[0], wantPost) {
			t.Fatalf("%s feed content = %q", host, feed.Contents)
		}
		if host != cfg.Domain && !strings.Contains(feed.Contents[0], wantFooter) {
			t.Errorf("%s feed is missing the plain footer code block: %q", host, feed.Contents[0])
		}
	}
}

func TestRoutes(t *testing.T) {
	t.Chdir("../../..")
	t.Setenv("PICO_PIPE_ENABLED", "false")
	logger := slog.New(slog.DiscardHandler)
	user := &db.User{ID: "user-1", Name: "tester"}
	posts := stub.NewPostsDB(logger, user)
	cfg := NewConfig("prose-test")
	cfg.Logger = logger
	for _, name := range []string{"hello", "raw"} {
		post := postfs.NewPost(name+".md", []byte("# "+name))
		post.UserID, post.Space, post.Title = user.ID, cfg.Space, name
		if _, err := posts.InsertPost(post); err != nil {
			t.Fatal(err)
		}
	}
	st, err := storage.NewStorageMemory(map[string]map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	web := &webRouter{cfg: cfg, db: posts, storage: st}
	handler := router.NewHostRouter(cfg.Domain, cfg.Space, web.mainMux(), web.sitesMux())

	site := "https://tester." + cfg.Domain
	for _, tt := range []struct {
		url    string
		status int
		// body is what the response holds, "" for anything.
		body string
		// exact means the response is body and nothing else.
		exact bool
	}{
		{url: site + "/hello", status: http.StatusOK, body: "<html"},
		{url: site + "/hello.html", status: http.StatusOK, body: "<html"},
		{url: site + "/hello.md", status: http.StatusOK, body: "# hello"},
		{url: site + "/hello.gmi", status: http.StatusOK, body: "# hello"},
		{url: site + "/raw/hello", status: http.StatusOK, body: "# hello"},
		{url: site + "/raw", status: http.StatusOK, body: "<html"},
		{url: site + "/raw.md", status: http.StatusOK, body: "# raw"},
		{url: site + "/raw/raw", status: http.StatusOK, body: "# raw"},
		{url: site + "/missing", status: http.StatusNotFound},
		// Images are served from the user's bucket, which they don't have.
		{url: site + "/cat.png", status: http.StatusUnprocessableEntity, body: "bucket does not exist"},
		{url: site + "/cat.png/s:500", status: http.StatusUnprocessableEntity, body: "bucket does not exist"},
		// A site serves its own robots.txt, which this user hasn't uploaded.
		{url: site + "/robots.txt", status: http.StatusOK, exact: true},
		{url: "https://" + cfg.Domain + "/robots.txt", status: http.StatusOK, body: "User-agent"},
		{url: site + "/read.css", status: http.StatusOK},
		{url: "https://" + cfg.Domain + "/read.css", status: http.StatusOK},
		{url: "https://" + cfg.Domain + "/hello", status: http.StatusNotFound},
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, tt.url, nil))
		got := res.Body.String()
		if res.Code != tt.status || !strings.Contains(got, tt.body) || (tt.exact && got != tt.body) {
			t.Errorf("%s = %d %.80q, want %d %q", tt.url, res.Code, got, tt.status, tt.body)
		}
	}
}
