package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gkampitakis/go-snaps/snaps"
	"github.com/picosh/pico/pkg/db"
	"github.com/picosh/pico/pkg/db/stub"
	"github.com/picosh/pico/pkg/shared"
	"github.com/picosh/pico/pkg/shared/router"
	"golang.org/x/crypto/ssh"
)

var testUserID = "user-1"
var testUsername = "user-a"

func TestPaymentWebhook(t *testing.T) {
	apiConfig := setupTest()

	event := OrderEvent{
		Meta: &OrderEventMeta{
			EventName: "order_created",
			CustomData: &CustomDataMeta{
				PicoUsername: testUsername,
			},
		},
		Data: &OrderEventData{
			Attr: &OrderEventDataAttr{
				UserEmail:   "auth@pico.test",
				CreatedAt:   time.Now(),
				Status:      "paid",
				OrderNumber: 1337,
			},
		},
	}
	jso, err := json.Marshal(event)
	bail(err)
	hash := router.HmacString(apiConfig.Cfg.SecretWebhook, string(jso))
	body := bytes.NewReader(jso)

	request := httptest.NewRequest("POST", mkpath("/webhook"), body)
	request.Header.Add("X-signature", hash)
	responseRecorder := httptest.NewRecorder()

	mux := authMux(apiConfig)
	mux.ServeHTTP(responseRecorder, request)

	testResponse(t, responseRecorder, 200, "text/plain")

	posts, err := apiConfig.Dbpool.FindPostsByUser(&db.Pager{Num: 1000, Page: 0}, testUserID, "feeds")
	if err != nil {
		t.Error("could not find posts for user")
	}
	for _, post := range posts.Data {
		if post.Filename != "pico-plus" {
			continue
		}
		expectedText := `=: email auth@pico.test
=: cron */10 * * * *
=: inline_content true
=> https://auth.pico.sh/rss/123
=> https://blog.pico.sh/rss`
		if post.Text != expectedText {
			t.Errorf("Want pico plus feed file %s, got %s", expectedText, post.Text)
		}
	}
}

func TestUser(t *testing.T) {
	apiConfig := setupTest()

	data := sishData{
		Username: testUsername,
	}
	jso, err := json.Marshal(data)
	bail(err)
	body := bytes.NewReader(jso)

	request := httptest.NewRequest("POST", mkpath("/user"), body)
	request.Header.Add("Authorization", "Bearer 123")
	responseRecorder := httptest.NewRecorder()

	mux := authMux(apiConfig)
	mux.ServeHTTP(responseRecorder, request)

	testResponse(t, responseRecorder, 200, "application/json")
}

func TestKey(t *testing.T) {
	apiConfig := setupTest()

	data := sishData{
		Username:  testUsername,
		PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFxVPgEqtWOa5l0QHZV6TQKhV+l46SAXU07c9RuHlGka test@pico",
	}
	jso, err := json.Marshal(data)
	bail(err)
	body := bytes.NewReader(jso)

	request := httptest.NewRequest("POST", mkpath("/key"), body)
	request.Header.Add("Authorization", "Bearer 123")
	responseRecorder := httptest.NewRecorder()

	mux := authMux(apiConfig)
	mux.ServeHTTP(responseRecorder, request)

	testResponse(t, responseRecorder, 200, "application/json")
}

func TestKeyReport(t *testing.T) {
	cases := []struct {
		name   string
		query  string
		token  string
		status int
		want   string
	}{
		{name: "with access", query: "?space=picd&report=1", token: "123", status: 200, want: `"space_access":true`},
		{name: "without access", query: "?space=nospace&report=1", token: "123", status: 200, want: `"space_access":false`},
		{name: "without access or report", query: "?space=nospace", token: "123", status: 401},
		{name: "report without the token", query: "?space=nospace&report=1", status: 401},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			apiConfig := setupTest()

			jso, err := json.Marshal(sishData{
				Username:  testUsername,
				PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFxVPgEqtWOa5l0QHZV6TQKhV+l46SAXU07c9RuHlGka test@pico",
			})
			bail(err)

			request := httptest.NewRequest("POST", mkpath("/key"+c.query), bytes.NewReader(jso))
			if c.token != "" {
				request.Header.Add("Authorization", "Bearer "+c.token)
			}
			responseRecorder := httptest.NewRecorder()

			authMux(apiConfig).ServeHTTP(responseRecorder, request)

			if responseRecorder.Code != c.status {
				t.Fatalf("status = %d, want %d", responseRecorder.Code, c.status)
			}

			body := responseRecorder.Body.String()
			if !strings.Contains(body, c.want) || (c.want != "" && !strings.Contains(body, `"name":"user-a"`)) {
				t.Errorf("body = %s, want the user and %s", body, c.want)
			}
		})
	}
}

// featureDB has only the features it lists, each active, and an invite
// when invited is set.
type featureDB struct {
	*AuthDb
	features map[string]bool
	invited  bool
}

func newFeatureDB(apiConfig *ApiConfig, invited bool, features ...string) *featureDB {
	f := &featureDB{AuthDb: apiConfig.Dbpool.(*AuthDb), features: map[string]bool{}, invited: invited}
	for _, name := range features {
		f.features[name] = true
	}
	return f
}

func (f *featureDB) FindFeature(userID string, feature string) (*db.FeatureFlag, error) {
	if !f.features[feature] {
		return nil, sql.ErrNoRows
	}
	expiresAt := time.Now().AddDate(0, 0, 1)
	return &db.FeatureFlag{UserID: userID, Name: feature, ExpiresAt: &expiresAt}, nil
}

func (f *featureDB) HasActiveInvite(userID string) (bool, error) {
	return f.invited, nil
}

// postKey asks /key about the test key, with the API token if one is given.
func postKey(t *testing.T, apiConfig *ApiConfig, query, token string) *httptest.ResponseRecorder {
	t.Helper()

	jso, err := json.Marshal(sishData{
		Username:  testUsername,
		PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFxVPgEqtWOa5l0QHZV6TQKhV+l46SAXU07c9RuHlGka test@pico",
	})
	bail(err)

	request := httptest.NewRequest("POST", mkpath("/key"+query), bytes.NewReader(jso))
	if token != "" {
		request.Header.Add("Authorization", "Bearer "+token)
	}
	responseRecorder := httptest.NewRecorder()

	authMux(apiConfig).ServeHTTP(responseRecorder, request)

	return responseRecorder
}

func TestKeyWithoutPlus(t *testing.T) {
	cases := []struct {
		name     string
		features []string
		query    string
		status   int
		want     string
	}{
		{name: "pico+", features: []string{"auth", "plus"}, query: "?space=picd", status: 200},
		{name: "pico+ without plus", features: []string{"auth", "plus"}, query: "?space=picd&plus=0", status: 401},
		{name: "the space's feature without plus", features: []string{"auth", "picd"}, query: "?space=picd&plus=0", status: 200},
		{name: "pico+ reported without plus", features: []string{"auth", "plus"}, query: "?space=picd&plus=0&report=1", status: 200, want: `"space_access":false`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			apiConfig := setupTest()
			apiConfig.Dbpool = newFeatureDB(apiConfig, false, c.features...)

			res := postKey(t, apiConfig, c.query, "123")

			if res.Code != c.status {
				t.Fatalf("status = %d, want %d", res.Code, c.status)
			}

			if body := res.Body.String(); !strings.Contains(body, c.want) {
				t.Errorf("body = %s, want %s", body, c.want)
			}
		})
	}
}

func TestKeyScopes(t *testing.T) {
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	bail(err)
	ca, err := ssh.NewSignerFromKey(caKey)
	bail(err)

	cases := []struct {
		name       string
		principals []string
		query      string
		token      string
		addr       string
		status     int
		want       string
	}{
		{name: "scoped", principals: []string{"picd:deploy:blog", "picd:read"}, query: "&scopes=1", token: "123", status: 200, want: `"scopes":[{"role":"deploy","resource":"blog"},{"role":"read"}]`},
		{name: "scoped with report", principals: []string{"picd:deploy:blog"}, query: "&scopes=1&report=1", token: "123", status: 200, want: `"space_access":true,"scopes":[{"role":"deploy","resource":"blog"}]`},
		{name: "scoped without scopes", principals: []string{"picd:deploy:blog"}, token: "123", status: 400},
		{name: "scoped without the token", principals: []string{"picd:deploy:blog"}, query: "&scopes=1", status: 400},
		{name: "another space's scopes", principals: []string{"pgs:deploy:blog"}, query: "&scopes=1", token: "123", status: 400},
		{name: "full", principals: []string{"picd", "picd:deploy:blog"}, query: "&scopes=1", token: "123", status: 200},
		{name: "address refused", principals: []string{"picd:deploy:blog"}, query: "&scopes=1", token: "123", addr: "192.0.2.1:22", status: 401},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cert := &ssh.Certificate{
				Key:             ca.PublicKey(),
				CertType:        ssh.UserCert,
				ValidPrincipals: c.principals,
				ValidBefore:     ssh.CertTimeInfinity,
			}
			if c.addr != "" {
				cert.CriticalOptions = map[string]string{"source-address": "198.51.100.0/24"}
			}
			bail(cert.SignCert(rand.Reader, ca))

			jso, err := json.Marshal(sishData{
				Username:      testUsername,
				PublicKey:     string(ssh.MarshalAuthorizedKey(cert)),
				RemoteAddress: c.addr,
			})
			bail(err)

			request := httptest.NewRequest("POST", mkpath("/key?space=picd"+c.query), bytes.NewReader(jso))
			if c.token != "" {
				request.Header.Add("Authorization", "Bearer "+c.token)
			}
			res := httptest.NewRecorder()
			authMux(setupTest()).ServeHTTP(res, request)

			if res.Code != c.status {
				t.Fatalf("status = %d, want %d", res.Code, c.status)
			}

			body := res.Body.String()
			if !strings.Contains(body, c.want) || (c.want == "" && strings.Contains(body, "scopes")) {
				t.Errorf("body = %s, want %s", body, c.want)
			}
		})
	}
}

func TestKeyRevoked(t *testing.T) {
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	bail(err)
	ca, err := ssh.NewSignerFromKey(caKey)
	bail(err)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	bail(err)
	key, err := ssh.NewPublicKey(pub)
	bail(err)

	byKey := func(userID, fingerprint, _ string) bool {
		return userID == testUserID && fingerprint == ssh.FingerprintSHA256(key)
	}
	byID := func(userID, _, keyID string) bool { return userID == testUserID && keyID == "ci" }
	other := func(userID, _, _ string) bool { return userID != testUserID }

	cases := []struct {
		name       string
		principals []string
		plain      bool
		revoked    func(userID, fingerprint, keyID string) bool
		err        error
		status     int
	}{
		{name: "full, by key", principals: []string{"picd"}, revoked: byKey, status: 401},
		{name: "full, by id", principals: []string{"picd"}, revoked: byID, status: 401},
		{name: "admin, by key", principals: []string{"admin"}, revoked: byKey, status: 401},
		{name: "scoped, by key", principals: []string{"picd:deploy:blog"}, revoked: byKey, status: 401},
		{name: "scoped, by id", principals: []string{"picd:deploy:blog"}, revoked: byID, status: 401},
		{name: "full, other account", principals: []string{"picd"}, revoked: other, status: 200},
		{name: "scoped, other account", principals: []string{"picd:deploy:blog"}, revoked: other, status: 200},
		{name: "full, lookup fails", principals: []string{"picd"}, err: errors.New("no table"), status: 500},
		{name: "scoped, lookup fails", principals: []string{"picd:deploy:blog"}, err: errors.New("no table"), status: 500},
		{name: "plain key", plain: true, revoked: byKey, status: 200},
		{name: "plain key, lookup fails", plain: true, err: errors.New("no table"), status: 200},
	}

	for _, c := range cases {
		for _, query := range []string{"&scopes=1", "&scopes=1&report=1&invited=1", "&scopes=1&plus=0&report=1"} {
			t.Run(c.name+query, func(t *testing.T) {
				offered := key
				if !c.plain {
					cert := &ssh.Certificate{Key: key, KeyId: "ci", CertType: ssh.UserCert, ValidPrincipals: c.principals, ValidBefore: ssh.CertTimeInfinity}
					bail(cert.SignCert(rand.Reader, ca))
					offered = cert
				}
				jso, err := json.Marshal(sishData{Username: testUsername, PublicKey: string(ssh.MarshalAuthorizedKey(offered))})
				bail(err)

				apiConfig := setupTest()
				authDB := NewAuthDb(apiConfig.Cfg.Logger)
				authDB.revoked, authDB.revokedErr = c.revoked, c.err
				apiConfig.Dbpool = authDB
				request := httptest.NewRequest("POST", mkpath("/key?space=picd"+query), bytes.NewReader(jso))
				request.Header.Add("Authorization", "Bearer 123")
				res := httptest.NewRecorder()
				authMux(apiConfig).ServeHTTP(res, request)

				if res.Code != c.status {
					t.Errorf("status = %d, want %d", res.Code, c.status)
				}
				if ok := c.status == 200; ok != (len(authDB.logs) == 1) || (!ok && strings.Contains(res.Body.String(), testUsername)) {
					t.Errorf("%d access logs and body %q with status %d", len(authDB.logs), res.Body, res.Code)
				}
			})
		}
	}
}

func TestKeyInvited(t *testing.T) {
	cases := []struct {
		name     string
		features []string
		invited  bool
		token    string
		status   int
		want     string
	}{
		{name: "not invited", status: 401},
		{name: "invited", invited: true, status: 200, want: `"space_access":false`},
		{name: "pico+", features: []string{"plus"}, status: 200, want: `"space_access":false`},
		{name: "the space's feature", features: []string{"picd"}, status: 200, want: `"space_access":true`},
		{name: "invited without the token", invited: true, token: "none", status: 401},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			apiConfig := setupTest()
			apiConfig.Dbpool = newFeatureDB(apiConfig, c.invited, append(c.features, "auth")...)

			token := c.token
			if token == "" {
				token = "123"
			}

			res := postKey(t, apiConfig, "?space=picd&plus=0&report=1&invited=1", token)

			if res.Code != c.status {
				t.Fatalf("status = %d, want %d", res.Code, c.status)
			}

			if body := res.Body.String(); !strings.Contains(body, c.want) {
				t.Errorf("body = %s, want %s", body, c.want)
			}
		})
	}
}

func TestCheckout(t *testing.T) {
	apiConfig := setupTest()

	request := httptest.NewRequest("GET", mkpath("/checkout/"+testUsername), strings.NewReader(""))
	request.Header.Add("Authorization", "Bearer 123")
	responseRecorder := httptest.NewRecorder()

	mux := authMux(apiConfig)
	mux.ServeHTTP(responseRecorder, request)

	loc := responseRecorder.Header().Get("Location")
	if loc != "https://picosh.lemonsqueezy.com/buy/73c26cf9-3fac-44c3-b744-298b3032a96b?discount=0&checkout[custom][username]=user-a" {
		t.Errorf("Have Location %s, want checkout", loc)
	}
	if responseRecorder.Code != http.StatusMovedPermanently {
		t.Errorf("Want status '%d', got '%d'", http.StatusMovedPermanently, responseRecorder.Code)
		return
	}
}

func TestRedirect(t *testing.T) {
	apiConfig := setupTest()
	mux := authMux(apiConfig)

	for redirectURI, want := range map[string]int{
		"https://chat.pico.test/callback":  http.StatusFound,
		"https://evil.test/callback":       http.StatusBadRequest,
		"http://chat.pico.test/callback":   http.StatusBadRequest,
		"https://chat.pico.test.evil.test": http.StatusBadRequest,
	} {
		form := fmt.Sprintf("token=123&response_type=code&redirect_uri=%s", redirectURI)
		request := httptest.NewRequest("POST", mkpath("/redirect"), strings.NewReader(form))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		responseRecorder := httptest.NewRecorder()
		mux.ServeHTTP(responseRecorder, request)

		if responseRecorder.Code != want {
			t.Errorf("redirect_uri %s: status %d, want %d", redirectURI, responseRecorder.Code, want)
		}
		if want == http.StatusFound && responseRecorder.Header().Get("Location") != "https://chat.pico.test/callback?code=123" {
			t.Errorf("Location = %s", responseRecorder.Header().Get("Location"))
		}
	}
}

func TestIntrospect(t *testing.T) {
	apiConfig := setupTest()

	request := httptest.NewRequest("POST", mkpath("/introspect?token=123"), strings.NewReader(""))
	responseRecorder := httptest.NewRecorder()

	mux := authMux(apiConfig)
	mux.ServeHTTP(responseRecorder, request)

	testResponse(t, responseRecorder, 200, "application/json")
}

func TestToken(t *testing.T) {
	apiConfig := setupTest()

	request := httptest.NewRequest("POST", mkpath("/token?code=123"), strings.NewReader(""))
	responseRecorder := httptest.NewRecorder()

	mux := authMux(apiConfig)
	mux.ServeHTTP(responseRecorder, request)

	testResponse(t, responseRecorder, 200, "application/json")
}

func TestAuthApi(t *testing.T) {
	apiConfig := setupTest()
	tt := []*ApiExample{
		{
			name:        "authorize",
			path:        "/authorize?response_type=json&client_id=333&redirect_uri=pico.test&scope=admin",
			status:      http.StatusOK,
			contentType: "text/html; charset=utf-8",
			dbpool:      apiConfig.Dbpool,
		},
		{
			name:        "rss",
			path:        "/rss/123",
			status:      http.StatusOK,
			contentType: "application/atom+xml",
			dbpool:      apiConfig.Dbpool,
		},
		{
			name:        "fileserver",
			path:        "/robots.txt",
			status:      http.StatusOK,
			contentType: "text/plain; charset=utf-8",
			dbpool:      apiConfig.Dbpool,
		},
		{
			name:        "well-known",
			path:        "/.well-known/oauth-authorization-server",
			status:      http.StatusOK,
			contentType: "application/json",
			dbpool:      apiConfig.Dbpool,
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest("GET", mkpath(tc.path), strings.NewReader(""))
			responseRecorder := httptest.NewRecorder()

			mux := authMux(apiConfig)
			mux.ServeHTTP(responseRecorder, request)

			testResponse(t, responseRecorder, tc.status, tc.contentType)
		})
	}
}

type ApiExample struct {
	name        string
	path        string
	status      int
	contentType string
	dbpool      db.DB
}

type AuthDb struct {
	*stub.StubDB
	Posts []*db.Post

	revoked    func(userID, fingerprint, keyID string) bool
	revokedErr error
	logs       []*db.AccessLog
}

func (a *AuthDb) IsCertRevoked(userID, fingerprint, keyID string) (bool, error) {
	return a.revoked != nil && a.revoked(userID, fingerprint, keyID), a.revokedErr
}

func (a *AuthDb) InsertAccessLog(log *db.AccessLog) error {
	a.logs = append(a.logs, log)
	return nil
}

func (a *AuthDb) AddPicoPlusUser(username, email, from, txid string) error {
	return nil
}

func (a *AuthDb) FindUserByName(username string) (*db.User, error) {
	return &db.User{ID: testUserID, Name: username}, nil
}

func (a *AuthDb) FindUserByKey(username string, pubkey string) (*db.User, error) {
	return &db.User{ID: testUserID, Name: username}, nil
}

func (a *AuthDb) FindUserByToken(token string) (*db.User, error) {
	if token != "123" {
		return nil, fmt.Errorf("invalid token")
	}
	return &db.User{ID: testUserID, Name: testUsername}, nil
}

func (a *AuthDb) FindKeysByUser(user *db.User) ([]*db.PublicKey, error) {
	return []*db.PublicKey{{ID: "1", UserID: user.ID, Name: "my-key", Key: "nice-pubkey", CreatedAt: &time.Time{}}}, nil
}

// FindFeature gives pico+ a fixed expiry for the feed snapshots, and every
// other feature an active flag.
func (a *AuthDb) FindFeature(userID string, feature string) (*db.FeatureFlag, error) {
	if feature == "nospace" {
		return nil, fmt.Errorf("feature not found")
	}
	now := time.Date(2021, 8, 15, 14, 30, 45, 100, time.UTC)
	expiresAt := now.AddDate(0, 0, 1)
	if feature != "plus" {
		expiresAt = time.Now().AddDate(0, 0, 1)
	}
	return &db.FeatureFlag{ID: "2", UserID: userID, Name: feature, ExpiresAt: &expiresAt, CreatedAt: &now}, nil
}

func (a *AuthDb) InsertPost(post *db.Post) (*db.Post, error) {
	a.Posts = append(a.Posts, post)
	return post, nil
}

func (a *AuthDb) FindPostsByUser(pager *db.Pager, userID, space string) (*db.Paginate[*db.Post], error) {
	return &db.Paginate[*db.Post]{
		Data: a.Posts,
	}, nil
}

func (a *AuthDb) InsertPostWithToken(post *db.Post, _ string, text func(string) string) error {
	post.Text = text("123")
	_, err := a.InsertPost(post)
	return err
}

func NewAuthDb(logger *slog.Logger) *AuthDb {
	sb := stub.NewStubDB(logger)
	return &AuthDb{
		StubDB: sb,
	}
}

func mkpath(path string) string {
	return fmt.Sprintf("https://auth.pico.test%s", path)
}

func setupTest() *ApiConfig {
	logger := shared.CreateLogger("auth-test", false)
	cfg := &Config{
		Issuer:        "auth.pico.test",
		Domain:        "http://0.0.0.0:3000",
		Port:          "3000",
		Secret:        "",
		SecretWebhook: "my-secret",
		RedirectHosts: []string{"chat.pico.test"},
	}
	cfg.Logger = logger
	db := NewAuthDb(cfg.Logger)
	apiConfig := &ApiConfig{
		Cfg:    cfg,
		Dbpool: db,
	}

	return apiConfig
}

func testResponse(t *testing.T, responseRecorder *httptest.ResponseRecorder, status int, contentType string) {
	if responseRecorder.Code != status {
		t.Errorf("Want status '%d', got '%d'", status, responseRecorder.Code)
		return
	}

	ct := responseRecorder.Header().Get("content-type")
	if ct != contentType {
		t.Errorf("Want content type '%s', got '%s'", contentType, ct)
		return
	}

	body := strings.TrimSpace(responseRecorder.Body.String())
	snaps.MatchSnapshot(t, body)
}

func bail(err error) {
	if err != nil {
		panic(bail)
	}
}

type stubDBWithFeatures struct {
	*stub.StubDB
	features map[string]bool
}

func (s *stubDBWithFeatures) FindFeature(userID string, feature string) (*db.FeatureFlag, error) {
	if !s.features[feature] {
		return nil, sql.ErrNoRows
	}
	expiresAt := time.Now().AddDate(0, 0, 1)
	return &db.FeatureFlag{UserID: userID, Name: feature, ExpiresAt: &expiresAt}, nil
}

func newStubDBWithFeatures(features ...string) *stubDBWithFeatures {
	featMap := make(map[string]bool)
	for _, f := range features {
		featMap[f] = true
	}
	return &stubDBWithFeatures{
		StubDB:   stub.NewStubDB(shared.CreateLogger("test", false)),
		features: featMap,
	}
}

func TestProsePostMetricDrainFeatureFlags(t *testing.T) {
	newPostVisit := func() *db.AnalyticsVisits {
		return &db.AnalyticsVisits{
			UserID:    testUserID,
			PostID:    "post-123",
			Host:      "user-a.prose.sh",
			Path:      "/my-post",
			IpAddress: "1.1.1.1",
			UserAgent: "Mozilla/5.0",
			Status:    200,
		}
	}

	newNonPostVisit := func() *db.AnalyticsVisits {
		return &db.AnalyticsVisits{
			UserID:    testUserID,
			PostID:    "",
			Host:      "user-a.prose.sh",
			Path:      "/",
			IpAddress: "1.1.1.1",
			UserAgent: "Mozilla/5.0",
			Status:    200,
		}
	}

	// 1. User without any features: both post and non-post should fail
	noFeaturesDB := newStubDBWithFeatures()
	err := router.AnalyticsVisitFromVisit(newPostVisit(), noFeaturesDB, "secret")
	if !errors.Is(err, router.ErrAnalyticsDisabled) {
		t.Fatalf("expected ErrAnalyticsDisabled for post without prose/plus, got: %v", err)
	}
	err = router.AnalyticsVisitFromVisit(newNonPostVisit(), noFeaturesDB, "secret")
	if !errors.Is(err, router.ErrAnalyticsDisabled) {
		t.Fatalf("expected ErrAnalyticsDisabled for non-post without analytics, got: %v", err)
	}

	// 2. User with "prose" feature: post visit succeeds, non-post fails
	proseDB := newStubDBWithFeatures("prose")
	err = router.AnalyticsVisitFromVisit(newPostVisit(), proseDB, "secret")
	if err != nil {
		t.Fatalf("expected post visit to succeed with prose feature, got: %v", err)
	}
	err = router.AnalyticsVisitFromVisit(newNonPostVisit(), proseDB, "secret")
	if !errors.Is(err, router.ErrAnalyticsDisabled) {
		t.Fatalf("expected non-post visit to fail without analytics feature, got: %v", err)
	}

	// 3. User with "plus" feature: post visit succeeds, non-post fails
	plusDB := newStubDBWithFeatures("plus")
	err = router.AnalyticsVisitFromVisit(newPostVisit(), plusDB, "secret")
	if err != nil {
		t.Fatalf("expected post visit to succeed with plus feature, got: %v", err)
	}
	err = router.AnalyticsVisitFromVisit(newNonPostVisit(), plusDB, "secret")
	if !errors.Is(err, router.ErrAnalyticsDisabled) {
		t.Fatalf("expected non-post visit to fail without analytics feature, got: %v", err)
	}

	// 4. User with "analytics" only: post visit fails (requires prose/plus), non-post succeeds
	analyticsDB := newStubDBWithFeatures("analytics")
	err = router.AnalyticsVisitFromVisit(newPostVisit(), analyticsDB, "secret")
	if !errors.Is(err, router.ErrAnalyticsDisabled) {
		t.Fatalf("expected post visit to fail without prose or plus feature, got: %v", err)
	}
	err = router.AnalyticsVisitFromVisit(newNonPostVisit(), analyticsDB, "secret")
	if err != nil {
		t.Fatalf("expected non-post visit to succeed with analytics feature, got: %v", err)
	}
}
