package db

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var ErrNameTaken = errors.New("username has already been claimed")
var ErrNameDenied = errors.New("username is on the denylist")
var ErrNameInvalid = errors.New("username has invalid characters in it")
var ErrPublicKeyTaken = errors.New("public key is already associated with another user")
var ErrPublicKeyIsCert = errors.New("ssh certificates can't be added as keys, add the certificate authority's public key instead")

// IsCertKey reports whether an authorized_keys line holds an ssh certificate.
// Accounts hold plain keys: a cert's own key is checked only through its CA.
func IsCertKey(key string) bool {
	keyType, _, _ := strings.Cut(strings.TrimSpace(key), " ")
	// ssh-ed25519-cert-v01@openssh.com and ssh-mldsa44-ed25519-cert are certs.
	name, _, _ := strings.Cut(keyType, "@")
	return strings.HasSuffix(strings.TrimSuffix(name, "-v01"), "-cert")
}

var ErrPostChanged = errors.New("post changed while it was being updated")
var ErrPaymentRecorded = errors.New("payment has already been recorded")

// sqlite uses string to BLOB type and postgres uses []uint8 for JSONB.
func tcast(value any) ([]byte, error) {
	switch val := value.(type) {
	// sqlite3 BLOB
	case string:
		return []byte(val), nil
	// postgres JSONB: []uint8
	default:
		b, ok := val.([]byte)
		if !ok {
			return []byte{}, errors.New("type assertion to []byte failed")
		}
		return b, nil
	}
}

type BlockSignups struct {
	ID        int64      `db:"id"`
	IP        string     `db:"ip"`
	Reason    string     `db:"reason"`
	CreatedAt *time.Time `db:"created_at"`
}

type PublicKey struct {
	ID        string     `json:"id" db:"id"`
	UserID    string     `json:"user_id" db:"user_id"`
	Name      string     `json:"name" db:"name"`
	Key       string     `json:"public_key" db:"public_key"`
	CreatedAt *time.Time `json:"created_at" db:"created_at"`
}

type User struct {
	ID        string     `json:"id" db:"id"`
	Name      string     `json:"name" db:"name"`
	PublicKey *PublicKey `json:"public_key,omitempty" db:"public_key,omitempty"`
	CreatedAt *time.Time `json:"created_at" db:"created_at"`
}

type PostData struct {
	ImgPath    string     `json:"img_path"`
	LastDigest *time.Time `json:"last_digest"`
	Attempts   int        `json:"attempts"`
}

// Make the Attrs struct implement the driver.Valuer interface. This method
// simply returns the JSON-encoded representation of the struct.
func (p PostData) Value() (driver.Value, error) {
	return json.Marshal(p)
}

// Make the Attrs struct implement the sql.Scanner interface. This method
// simply decodes a JSON-encoded value into the struct fields.
func (p *PostData) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, &p)
}

type Project struct {
	ID         string     `json:"id" db:"id"`
	UserID     string     `json:"user_id" db:"user_id"`
	Name       string     `json:"name" db:"name"`
	ProjectDir string     `json:"project_dir" db:"project_dir"`
	Username   string     `json:"username" db:"username"`
	Acl        ProjectAcl `json:"acl" db:"acl"`
	Blocked    string     `json:"blocked" db:"blocked"`
	CreatedAt  *time.Time `json:"created_at" db:"created_at"`
	UpdatedAt  *time.Time `json:"updated_at" db:"updated_at"`
}

type ProjectAcl struct {
	Type string   `json:"type" db:"type"` // public, pico, pubkeys, private, http-pass, http-basic
	Data []string `json:"data" db:"data"`
}

// DisplayData is the ACL data safe to print, with passwords hidden.
func (p ProjectAcl) DisplayData() []string {
	switch p.Type {
	case "http-pass":
		if len(p.Data) > 0 {
			return []string{"(password set)"}
		}
	case "http-basic":
		users := make([]string, 0, len(p.Data))
		for _, entry := range p.Data {
			user, _, _ := strings.Cut(entry, ":")
			users = append(users, user)
		}
		return users
	}
	return p.Data
}

// Make the Attrs struct implement the driver.Valuer interface. This method
// simply returns the JSON-encoded representation of the struct.
func (p ProjectAcl) Value() (driver.Value, error) {
	return json.Marshal(p)
}

// Make the Attrs struct implement the sql.Scanner interface. This method
// simply decodes a JSON-encoded value into the struct fields.
func (p *ProjectAcl) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &p)
}

type FeedItemData struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Content     string     `json:"content"`
	Link        string     `json:"link"`
	PublishedAt *time.Time `json:"published_at"`
}

// Make the Attrs struct implement the driver.Valuer interface. This method
// simply returns the JSON-encoded representation of the struct.
func (p FeedItemData) Value() (driver.Value, error) {
	return json.Marshal(p)
}

// Make the Attrs struct implement the sql.Scanner interface. This method
// simply decodes a JSON-encoded value into the struct fields.
func (p *FeedItemData) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, &p)
}

type Post struct {
	ID          string     `json:"id" db:"id"`
	UserID      string     `json:"user_id" db:"user_id"`
	Filename    string     `json:"filename" db:"filename"`
	Slug        string     `json:"slug" db:"slug"`
	Title       string     `json:"title" db:"title"`
	Text        string     `json:"text" db:"text"`
	Description string     `json:"description" db:"description"`
	CreatedAt   *time.Time `json:"created_at" db:"created_at"`
	PublishAt   *time.Time `json:"publish_at" db:"publish_at"`
	Username    string     `json:"username" db:"name"`
	UpdatedAt   *time.Time `json:"updated_at" db:"updated_at"`
	ExpiresAt   *time.Time `json:"expires_at" db:"expires_at"`
	Hidden      bool       `json:"hidden" db:"hidden"`
	Views       int        `json:"views" db:"views"`
	Space       string     `json:"space" db:"cur_space"`
	Shasum      string     `json:"shasum" db:"shasum"`
	FileSize    int        `json:"file_size" db:"file_size"`
	MimeType    string     `json:"mime_type" db:"mime_type"`
	Data        PostData   `json:"data" db:"data"`
	Tags        []string   `json:"tags" db:"-"`

	// computed
	IsVirtual bool `db:"-"`
	Score     int  `json:"score" db:"score"`
}

type Paginate[T any] struct {
	Data []T
}

type VisitInterval struct {
	Interval        *time.Time `json:"interval" db:"interval"`
	Visitors        int        `json:"visitors" db:"visitors"`
	MobileVisitors  int        `json:"mobile_visitors" db:"mobile_visitors"`
	DesktopVisitors int        `json:"desktop_visitors" db:"desktop_visitors"`
}

type VisitUrl struct {
	Url   string `json:"url" db:"url"`
	Count int    `json:"count" db:"count"`
}

type SummaryOpts struct {
	Interval string
	Origin   time.Time
	Host     string
	Path     string
	UserID   string
	Limit    int
}

type SummaryVisits struct {
	Intervals    []*VisitInterval `json:"intervals"`
	TopUrls      []*VisitUrl      `json:"top_urls"`
	NotFoundUrls []*VisitUrl      `json:"not_found_urls"`
	TopReferers  []*VisitUrl      `json:"top_referers"`
}

type PostAnalytics struct {
	ID       string     `json:"id" db:"id"`
	PostID   string     `json:"post_id" db:"post_id"`
	Views    int        `json:"views" db:"views"`
	UpdateAt *time.Time `json:"updated_at" db:"updated_at"`
}

type AnalyticsVisits struct {
	ID          string `json:"id" db:"id"`
	UserID      string `json:"user_id" db:"user_id"`
	ProjectID   string `json:"project_id" db:"project_id"`
	PostID      string `json:"post_id" db:"post_id"`
	Namespace   string `json:"namespace" db:"namespace"`
	Host        string `json:"host" db:"host"`
	Path        string `json:"path" db:"path"`
	IpAddress   string `json:"ip_address" db:"ip_address"`
	UserAgent   string `json:"user_agent" db:"user_agent"`
	Referer     string `json:"referer" db:"referer"`
	Status      int    `json:"status" db:"status"`
	ContentType string `json:"content_type" db:"content_type"`
}

// IsMobileUserAgent checks common mobile user-agent patterns.
// TODO: replace with a proper UA parser library (e.g., mssola/useragent).
func IsMobileUserAgent(userAgent string) bool {
	ua := strings.ToLower(userAgent)
	mobileKeywords := []string{
		"mobile",
		"android",
		"iphone",
		"ipad",
		"ipod",
		"blackberry",
		"windows phone",
	}
	for _, kw := range mobileKeywords {
		if strings.Contains(ua, kw) {
			return true
		}
	}
	return false
}

type AccessLogData struct{}

func (p *AccessLogData) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, &p)
}

type AccessLog struct {
	ID        string        `json:"id" db:"id"`
	UserID    string        `json:"user_id" db:"user_id"`
	Service   string        `json:"service" db:"service"`
	Pubkey    string        `json:"pubkey" db:"pubkey"`
	Identity  string        `json:"identity" db:"identity"`
	Data      AccessLogData `json:"data" db:"data"`
	CreatedAt *time.Time    `json:"created_at" db:"created_at"`
}

// Kinds of CertRevocation.
const (
	CertRevocationKey = "key"
	CertRevocationID  = "id"
)

// CertRevocation refuses the certs signed by an account's CAs that are for a
// key, by its fingerprint, or that have a KeyId.
type CertRevocation struct {
	UserID    string     `json:"user_id" db:"user_id"`
	Kind      string     `json:"kind" db:"kind"`
	Value     string     `json:"value" db:"value"`
	Note      string     `json:"note" db:"note"`
	CreatedAt *time.Time `json:"created_at" db:"created_at"`
}

// IsCertRevokedQuery is what postgres and sqlite run for IsCertRevoked.
const IsCertRevokedQuery = `SELECT EXISTS (
	SELECT 1 FROM cert_revocations
	WHERE user_id=$1 AND ((kind='key' AND value=$2) OR (kind='id' AND value=$3))
)`

// LoggedCert is a cert as access logs hold it. Rows are written before the
// client proves it has the key, and older ones before the cert was verified.
type LoggedCert struct {
	Pubkey   string     `json:"pubkey" db:"pubkey"`
	LastSeen *time.Time `json:"last_seen" db:"last_seen"`
}

type Pager struct {
	Num  int
	Page int
}

type FeedItem struct {
	ID        string       `json:"id" db:"id"`
	PostID    string       `json:"post_id" db:"post_id"`
	GUID      string       `json:"guid" db:"guid"`
	Data      FeedItemData `json:"data" db:"data"`
	CreatedAt *time.Time   `json:"created_at" db:"created_at"`
}

type Token struct {
	ID        string     `json:"id" db:"id"`
	UserID    string     `json:"user_id" db:"user_id"`
	Name      string     `json:"name" db:"name"`
	CreatedAt *time.Time `json:"created_at" db:"created_at"`
	ExpiresAt *time.Time `json:"expires_at" db:"expires_at"`
}

type FormEntry struct {
	ID        string        `json:"id" db:"id"`
	UserID    string        `json:"-" db:"user_id"`
	Name      string        `json:"-" db:"name"`
	Data      FormEntryData `json:"data" db:"data"`
	CreatedAt *time.Time    `json:"created_at" db:"created_at"`
}

type FormEntryData map[string]interface{}

// Make the FormEntry struct implement the driver.Valuer interface.
func (f FormEntryData) Value() (driver.Value, error) {
	return json.Marshal(f)
}

// Make the FormEntry struct implement the sql.Scanner interface.
func (f *FormEntryData) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &f)
}

type FeatureFlag struct {
	ID               string          `json:"id" db:"id"`
	UserID           string          `json:"user_id" db:"user_id"`
	PaymentHistoryID sql.NullString  `json:"payment_history_id" db:"payment_history_id"`
	Name             string          `json:"name" db:"name"`
	CreatedAt        *time.Time      `json:"created_at" db:"created_at"`
	ExpiresAt        *time.Time      `json:"expires_at" db:"expires_at"`
	Data             FeatureFlagData `json:"data" db:"data"`
}

func NewFeatureFlag(userID, name string, storageMax uint64, fileMax int64, specialFileMax int64) *FeatureFlag {
	return &FeatureFlag{
		UserID: userID,
		Name:   name,
		Data: FeatureFlagData{
			StorageMax:     storageMax,
			FileMax:        fileMax,
			SpecialFileMax: specialFileMax,
		},
	}
}

func (ff *FeatureFlag) FindStorageMax(defaultSize uint64) uint64 {
	if ff.Data.StorageMax == 0 {
		return defaultSize
	}
	return ff.Data.StorageMax
}

func (ff *FeatureFlag) FindFileMax(defaultSize int64) int64 {
	if ff.Data.FileMax == 0 {
		return defaultSize
	}
	return ff.Data.FileMax
}

func (ff *FeatureFlag) FindSpecialFileMax(defaultSize int64) int64 {
	if ff.Data.SpecialFileMax == 0 {
		return defaultSize
	}
	return ff.Data.SpecialFileMax
}

func (ff *FeatureFlag) IsValid() bool {
	if ff.ExpiresAt.IsZero() {
		return false
	}
	return ff.ExpiresAt.After(time.Now())
}

type FeatureFlagData struct {
	StorageMax     uint64 `json:"storage_max" db:"storage_max"`
	FileMax        int64  `json:"file_max" db:"file_max"`
	SpecialFileMax int64  `json:"special_file_max" db:"special_file_max"`
}

// Make the Attrs struct implement the driver.Valuer interface. This method
// simply returns the JSON-encoded representation of the struct.
func (p FeatureFlagData) Value() (driver.Value, error) {
	return json.Marshal(p)
}

// Make the Attrs struct implement the sql.Scanner interface. This method
// simply decodes a JSON-encoded value into the struct fields.
func (p *FeatureFlagData) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, &p)
}

type PaymentHistoryData struct {
	Notes string `json:"notes"`
	TxID  string `json:"tx_id"`
}

// Make the Attrs struct implement the driver.Valuer interface. This method
// simply returns the JSON-encoded representation of the struct.
func (p PaymentHistoryData) Value() (driver.Value, error) {
	return json.Marshal(p)
}

// Make the Attrs struct implement the sql.Scanner interface. This method
// simply decodes a JSON-encoded value into the struct fields.
func (p *PaymentHistoryData) Scan(value any) error {
	b, err := tcast(value)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, &p)
}

type ErrMultiplePublicKeys struct{}

func (m *ErrMultiplePublicKeys) Error() string {
	return "there are multiple users with this public key, you must provide the username when using SSH: `ssh <user>@<domain>`\n"
}

type UserStats struct {
	Prose  UserServiceStats
	Pastes UserServiceStats
	Feeds  UserServiceStats
	Pages  UserServiceStats
}

type UserServiceStats struct {
	Service          string
	Num              int
	FirstCreatedAt   time.Time
	LastestCreatedAt time.Time
	LatestUpdatedAt  time.Time
}

type TunsEventLog struct {
	ID             string     `json:"id" db:"id"`
	ServerID       string     `json:"server_id" db:"server_id"`
	Time           *time.Time `json:"time" db:"time"`
	User           string     `json:"user" db:"user"`
	UserId         string     `json:"user_id" db:"user_id"`
	RemoteAddr     string     `json:"remote_addr" db:"remote_addr"`
	EventType      string     `json:"event_type" db:"event_type"`
	TunnelID       string     `json:"tunnel_id" db:"tunnel_id"`
	TunnelType     string     `json:"tunnel_type" db:"tunnel_type"`
	ConnectionType string     `json:"connection_type" db:"connection_type"`
	CreatedAt      *time.Time `json:"created_at" db:"created_at"`
}

type PipeMonitor struct {
	ID        string        `json:"id" db:"id"`
	UserId    string        `json:"user_id" db:"user_id"`
	Topic     string        `json:"topic" db:"topic"`
	WindowDur time.Duration `json:"window_dur" db:"window_dur"`
	WindowEnd *time.Time    `json:"window_end" db:"window_end"`
	LastPing  *time.Time    `json:"last_ping" db:"last_ping"`
	CreatedAt *time.Time    `json:"created_at" db:"created_at"`
	UpdatedAt *time.Time    `json:"updated_at" db:"updated_at"`
}

type PipeMonitorHistory struct {
	ID        string        `json:"id" db:"id"`
	MonitorID string        `json:"monitor_id" db:"monitor_id"`
	WindowDur time.Duration `json:"window_dur" db:"window_dur"`
	WindowEnd *time.Time    `json:"window_end" db:"window_end"`
	LastPing  *time.Time    `json:"last_ping" db:"last_ping"`
	CreatedAt *time.Time    `json:"created_at" db:"created_at"`
	UpdatedAt *time.Time    `json:"updated_at" db:"updated_at"`
}

type UptimeResult struct {
	TotalDuration  time.Duration
	UptimeDuration time.Duration
	UptimePercent  float64
}

type Invite struct {
	ID           string     `db:"id"`
	FromUserID   string     `db:"from_user_id"`
	ToUserID     string     `db:"to_user_id"`
	CreatedAt    *time.Time `db:"created_at"`
	FromUserName string     `db:"from_user_name"`
	ToUserName   string     `db:"to_user_name"`
}

func ComputeUptime(history []*PipeMonitorHistory, from, to time.Time) UptimeResult {
	totalDuration := to.Sub(from)
	if totalDuration <= 0 {
		return UptimeResult{}
	}

	if len(history) == 0 {
		return UptimeResult{TotalDuration: totalDuration}
	}

	type interval struct {
		start, end time.Time
	}

	var intervals []interval
	for _, h := range history {
		if h.WindowEnd == nil {
			continue
		}
		windowStart := h.WindowEnd.Add(-h.WindowDur)
		windowEnd := *h.WindowEnd

		if windowStart.Before(from) {
			windowStart = from
		}
		if windowEnd.After(to) {
			windowEnd = to
		}

		if windowStart.Before(windowEnd) {
			intervals = append(intervals, interval{start: windowStart, end: windowEnd})
		}
	}

	if len(intervals) == 0 {
		return UptimeResult{TotalDuration: totalDuration}
	}

	// Sort by start time
	for i := range intervals {
		for j := i + 1; j < len(intervals); j++ {
			if intervals[j].start.Before(intervals[i].start) {
				intervals[i], intervals[j] = intervals[j], intervals[i]
			}
		}
	}

	// Merge overlapping intervals
	merged := []interval{intervals[0]}
	for _, curr := range intervals[1:] {
		last := &merged[len(merged)-1]
		if !curr.start.After(last.end) {
			if curr.end.After(last.end) {
				last.end = curr.end
			}
		} else {
			merged = append(merged, curr)
		}
	}

	var uptimeDuration time.Duration
	for _, iv := range merged {
		uptimeDuration += iv.end.Sub(iv.start)
	}

	uptimePercent := float64(uptimeDuration) / float64(totalDuration) * 100

	return UptimeResult{
		TotalDuration:  totalDuration,
		UptimeDuration: uptimeDuration,
		UptimePercent:  uptimePercent,
	}
}

func (m *PipeMonitor) Status() error {
	if m.LastPing == nil {
		return fmt.Errorf("no ping received yet")
	}
	if m.WindowEnd == nil {
		return fmt.Errorf("window end not set")
	}
	now := time.Now().UTC()
	if now.After(*m.WindowEnd) {
		return fmt.Errorf(
			"window expired at %s",
			m.WindowEnd.UTC().Format("2006-01-02 15:04:05Z"),
		)
	}
	windowStart := m.WindowEnd.Add(-m.WindowDur)
	lastPingAfterStart := !m.LastPing.Before(windowStart)
	if !lastPingAfterStart {
		return fmt.Errorf(
			"last ping before window start: %s",
			windowStart.UTC().Format("2006-01-02 15:04:05Z"),
		)
	}
	return nil
}

func (m *PipeMonitor) GetNextWindow() *time.Time {
	win := m.WindowEnd.Add(m.WindowDur)
	return &win
}

var NameValidator = regexp.MustCompile("^[a-zA-Z0-9]{1,50}$")
var DenyList = []string{
	"admin",
	"abuse",
	"cgi",
	"ops",
	"help",
	"spec",
	"root",
	"new",
	"create",
	"www",
	"public",
	"global",
	"g",
	"root",
	"localhost",
	"ams",
	"ash",
	"nue",
}

type UserDB interface {
	RegisterUser(name, pubkey, comment, ip string) (*User, error)
	FindUsers() ([]*User, error)
	FindUserByName(name string) (*User, error)
	FindUserByKey(name string, pubkey string) (*User, error)
	FindUserByPubkey(pubkey string) (*User, error)
	FindUser(userID string) (*User, error)
	FindUserStats(userID string) (*UserStats, error)
}

// AuthDB is what an SSH server needs to authenticate and log its users.
type AuthDB interface {
	FindUser(userID string) (*User, error)
	FindUserByPubkey(pubkey string) (*User, error)
	FindUserByName(name string) (*User, error)
	FindFeature(userID string, feature string) (*FeatureFlag, error)
	InsertAccessLog(log *AccessLog) error
	// IsCertRevoked reports whether an account revoked certs for a key, by its
	// fingerprint, or certs with keyID.
	IsCertRevoked(userID, fingerprint, keyID string) (bool, error)
}

type KeyDB interface {
	UpdatePublicKey(pubkeyID, name string) (*PublicKey, error)
	InsertPublicKey(userID, pubkey, name string) error
	FindKeysByUser(user *User) ([]*PublicKey, error)
	RemoveKeys(pubkeyIDs []string) error
}

type TokenDB interface {
	FindUserByToken(token string) (*User, error)
	FindTokensByUser(userID string) ([]*Token, error)
	InsertToken(userID, name string) (string, error)
	InsertTemporaryToken(userID, name string, expiresAt time.Time) (id, token string, err error)
	RemoveToken(tokenID string) error
}

// PostDB is the posts storage that prose, pastes and feeds share. Each
// keeps its posts in its own space.
type PostDB interface {
	FindPostsByUser(pager *Pager, userID string, space string) (*Paginate[*Post], error)
	FindAllPostsByUser(userID string, space string) ([]*Post, error)
	FindPostWithFilename(filename string, userID string, space string) (*Post, error)
	FindPostWithSlug(slug string, userID string, space string) (*Post, error)
	FindPost(postID string) (*Post, error)
	InsertPost(post *Post) (*Post, error)
	InsertPostWithToken(post *Post, tokenName string, text func(token string) string) error
	UpdatePost(post *Post) (*Post, error)
	// RenamePost moves cur to next's filename, with the slug, title,
	// description, publish date, hidden flag, expiry, mime type, tags and
	// aliases that name gives it, and removes replaced when it is set, all
	// in one transaction. It returns ErrPostChanged when either post no
	// longer matches what the caller read.
	RenamePost(cur, next, replaced *Post, tags, aliases []string) (*Post, error)
	RemovePosts(postIDs []string) error
}

type TagDB interface {
	ReplaceTagsByPost(tags []string, postID string) error
	ReplaceAliasesByPost(aliases []string, postID string) error
}

type AnalyticsDB interface {
	InsertVisit(view *AnalyticsVisits) error
	VisitSummary(opts *SummaryOpts) (*SummaryVisits, error)
	FindVisitSiteList(opts *SummaryOpts) ([]*VisitUrl, error)
	VisitUrlNotFound(opts *SummaryOpts) ([]*VisitUrl, error)
}

type FeatureDB interface {
	AddPicoPlusUser(username, email, paymentType, txId string) error
	AddFeatureUser(username, name string) error
	FindFeature(userID string, feature string) (*FeatureFlag, error)
	FindFeaturesByUser(userID string) ([]*FeatureFlag, error)
	InsertFeature(userID, name string, expiresAt time.Time) (*FeatureFlag, error)
	RemoveFeature(userID, names string) error
}

type ProjectDB interface {
	UpsertProject(userID, name, projectDir string) (*Project, error)
	FindProjectByName(userID, name string) (*Project, error)
}

type TunsDB interface {
	InsertTunsEventLog(log *TunsEventLog) error
	FindTunsEventLogs(userID string) ([]*TunsEventLog, error)
	FindTunsEventLogsByAddr(userID, addr string) ([]*TunsEventLog, error)
}

type AccessLogDB interface {
	InsertAccessLog(log *AccessLog) error
	FindAccessLogs(userID string, fromDate *time.Time) ([]*AccessLog, error)
	FindPubkeysInAccessLogs(userID string) ([]string, error)
	FindAccessLogsByPubkey(pubkey string, fromDate *time.Time) ([]*AccessLog, error)
}

type CertDB interface {
	IsCertRevoked(userID, fingerprint, keyID string) (bool, error)
	FindCertRevocations(userID string) ([]*CertRevocation, error)
	// InsertCertRevocation and RemoveCertRevocation report whether they
	// changed anything.
	InsertCertRevocation(rev *CertRevocation) (bool, error)
	RemoveCertRevocation(userID, kind, value string) (bool, error)
	// FindCertsInAccessLogs returns the latest certs, and whether it left out
	// any that are too large or too many.
	FindCertsInAccessLogs(userID string) (certs []*LoggedCert, partial bool, err error)
}

type InviteDB interface {
	FindWhoInvitedUser(toUserID string) (string, error)
	FindInvitesByUser(userID string) ([]*Invite, error)
	InviteUser(fromUserID string, toUserID string) error
	// HasActiveInvite reports whether a user was invited and still has a
	// service the invite granted.
	HasActiveInvite(userID string) (bool, error)
}

// DB is the storage apps share. Each app declares the subset it uses, and
// keeps the queries only it makes in its own package.
type DB interface {
	UserDB
	KeyDB
	TokenDB
	PostDB
	TagDB
	AnalyticsDB
	FeatureDB
	ProjectDB
	TunsDB
	AccessLogDB
	CertDB
	InviteDB

	FindPosts() ([]*Post, error)

	Close() error
}

// SetLimits fills in the flag's storage, file and special file limits, using
// the defaults where the flag sets none.
func (ff *FeatureFlag) SetLimits(storageMax uint64, fileMax, specialFileMax int64) {
	ff.Data.StorageMax = ff.FindStorageMax(storageMax)
	ff.Data.FileMax = ff.FindFileMax(fileMax)
	ff.Data.SpecialFileMax = ff.FindSpecialFileMax(specialFileMax)
}

// FindAccess returns the flag that lets a user use a service: pico+, or the
// service's own feature. The error says why a user has neither.
func FindAccess(dbpool interface {
	FindFeature(userID string, feature string) (*FeatureFlag, error)
}, userID, service string) (*FeatureFlag, error) {
	ff, err := dbpool.FindFeature(userID, "plus")
	if err == nil {
		if ff.IsValid() {
			return ff, nil
		}
		err = fmt.Errorf("ERROR: your pico+ has expired: https://blog.pico.sh/ann-038-pico-invite-system")
	}

	ffService, serviceErr := dbpool.FindFeature(userID, service)
	if serviceErr == nil {
		if ffService.IsValid() {
			return ffService, nil
		}
		serviceErr = fmt.Errorf("ERROR: your %s access has expired: https://blog.pico.sh/ann-038-pico-invite-system", service)
	}

	if err != nil && strings.Contains(err.Error(), "expired") {
		return nil, err
	}
	if serviceErr != nil && strings.Contains(serviceErr.Error(), "expired") {
		return nil, serviceErr
	}
	return nil, fmt.Errorf("ERROR: uploading to %s requires an invitation or pico+: https://blog.pico.sh/ann-038-pico-invite-system", service)
}

// HasFeature reports whether a user has a feature that has not expired.
func HasFeature(dbpool interface {
	FindFeature(userID string, feature string) (*FeatureFlag, error)
}, userID, feature string) bool {
	ff, err := dbpool.FindFeature(userID, feature)
	return err == nil && ff.IsValid()
}

func HasPlusOrSpace(dbpool interface {
	FindFeature(userID string, feature string) (*FeatureFlag, error)
}, userID, space string) bool {
	return HasFeature(dbpool, userID, "plus") || HasFeature(dbpool, userID, space)
}
