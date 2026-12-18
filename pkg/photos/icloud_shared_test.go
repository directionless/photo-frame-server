package photos

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ckAccessToken stands in for the access token a resolve hands out. Like the
// album's token, no log line or error may contain it.
const ckAccessToken = "ACCESS+s3cr3t/token"

// fakeCloudKit plays ckdatabasews (resolve) and the database host (query,
// lookup, downloads) on one server.
type fakeCloudKit struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	hits     map[string]int // "resolve", "query", "lookup", "download"
	token    string         // the access token resolve hands out now
	ttl      int64          // its tokenTTL, ms
	refuse   bool           // query and lookup answer 401 to any token
	resolved string         // resolve's serverErrorCode, if set
	pages    [][]string     // query pages, each a list of JSON records
	host     string         // databasePartition to hand out; "" for the server's
}

func newFakeCloudKit(t *testing.T) *fakeCloudKit {
	f := &fakeCloudKit{t: t, hits: map[string]int{}, token: ckAccessToken, ttl: 1200000}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCloudKit) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[key]
}

func (f *fakeCloudKit) set(fn func(f *fakeCloudKit)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

const ckZone = `{"zoneName":"SharedCollection-1","ownerRecordName":"_owner","zoneType":"REGULAR_CUSTOM_ZONE"}`

// ckMaster is a CPLMaster record. res maps a field prefix to the file's
// checksum, width and height.
func ckMaster(name, itemType string, orientation int, res map[string][3]any, extra string) string {
	var fields []string
	for d, v := range res {
		fields = append(fields,
			fmt.Sprintf(`"%sRes":{"value":{"fileChecksum":%q,"size":"10","downloadURL":"{{BASE}}/B/%s/${f}?o=1"},"type":"ASSETID"}`, d, v[0], v[0]),
			fmt.Sprintf(`"%sWidth":{"value":%v,"type":"INT64"}`, d, v[1]),
			fmt.Sprintf(`"%sHeight":{"value":%v,"type":"INT64"}`, d, v[2]))
	}
	fields = append(fields,
		fmt.Sprintf(`"itemType":{"value":%q,"type":"STRING"}`, itemType),
		fmt.Sprintf(`"originalOrientation":{"value":%d,"type":"INT64"}`, orientation))
	if extra != "" {
		fields = append(fields, extra)
	}
	return fmt.Sprintf(`{"recordName":%q,"recordType":"CPLMaster","fields":{%s}}`, name, strings.Join(fields, ","))
}

// ckAssetRec is a CPLAsset record for master, dated ms after the epoch.
func ckAssetRec(name, master string, ms int64) string {
	return fmt.Sprintf(`{"recordName":%q,"recordType":"CPLAsset","fields":{"assetDate":{"value":%d,"type":"TIMESTAMP"},"masterRef":{"value":{"recordName":%q,"action":"DELETE_SELF","zoneID":%s},"type":"REFERENCE"}}}`, name, ms, master, ckZone)
}

// standardPages is an album over two pages: a HEIC photo with a medium JPEG,
// a JPEG original turned a quarter, a HEIC with only its original (skipped),
// and a video (skipped).
func standardPages() [][]string {
	return [][]string{
		{
			ckMaster("M/heic+1", "public.heic", 6, map[string][3]any{
				"resJPEGMed":   {"medsum1", 1536, 2048},
				"resJPEGThumb": {"thumbsum1", 360, 480},
				"resOriginal":  {"origsum1", 4032, 3024},
			}, `"resOriginalFileType":{"value":"public.heic","type":"STRING"}`),
			ckAssetRec("asset-1", "M/heic+1", 1788197448393),
			ckMaster("M/jpeg2", "public.jpeg", 6, map[string][3]any{
				"resOriginal": {"origsum2", 2048, 1536},
			}, `"resOriginalFileType":{"value":"public.jpeg","type":"STRING"}`),
			ckAssetRec("asset-2", "M/jpeg2", 1788197449000),
		},
		{
			ckMaster("M/heiconly", "public.heic", 1, map[string][3]any{
				"resOriginal": {"origsum3", 4032, 3024},
			}, `"resOriginalFileType":{"value":"public.heic","type":"STRING"}`),
			ckAssetRec("asset-3", "M/heiconly", 1788197450000),
			ckMaster("M/video", "com.apple.quicktime-movie", 1, map[string][3]any{
				"resJPEGMed": {"poster", 1920, 1080},
			}, ""),
			ckAssetRec("asset-4", "M/video", 1788197451000),
		},
	}
}

func (f *fakeCloudKit) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/B/") {
		f.mu.Lock()
		f.hits["download"]++
		f.mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/photo") {
			f.t.Errorf("download path %q: ${f} not filled in", r.URL.Path)
		}
		_, _ = io.WriteString(w, "bytes of "+strings.Split(r.URL.Path, "/")[2])
		return
	}
	b, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "text/plain" || !strings.HasPrefix(r.Header.Get("User-Agent"), "photo-frame-server/") {
		f.t.Errorf("bad request: %s %s %v", r.Method, r.URL.Path, r.Header)
	}
	var req map[string]json.RawMessage
	if err := json.Unmarshal(b, &req); err != nil {
		f.t.Errorf("body %q: %v", b, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case ckDatabase + "public/records/resolve":
		f.hits["resolve"]++
		if want := `[{"value":"` + testToken + `"}]`; string(req["shortGUIDs"]) != want {
			f.t.Errorf("resolve shortGUIDs = %s, want %s", req["shortGUIDs"], want)
		}
		if f.resolved != "" {
			_, _ = fmt.Fprintf(w, `{"results":[{"serverErrorCode":%q}]}`, f.resolved)
			return
		}
		host := f.host
		if host == "" {
			host = f.srv.URL + "/"
		}
		_, _ = fmt.Fprintf(w, `{"results":[{"zoneID":%s,"share":{"fields":{"cloudkit.title":{"value":"Family","type":"STRING"}}},"anonymousPublicAccess":{"token":%q,"tokenTTL":%d,"databasePartition":%q}}]}`,
			ckZone, f.token, f.ttl, host)
		return
	case ckDatabase + "shared/records/query", ckDatabase + "shared/records/lookup":
	default:
		f.t.Errorf("unexpected path %q", r.URL.Path)
		http.NotFound(w, r)
		return
	}
	api := strings.TrimPrefix(r.URL.Path, ckDatabase+"shared/records/")
	f.hits[api]++
	if got := r.URL.Query().Get("publicAccessAuthToken"); f.refuse || got != f.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"serverErrorCode":"AUTHENTICATION_FAILED"}`)
		return
	}
	if string(req["zoneID"]) != ckZone {
		f.t.Errorf("%s zoneID = %s", api, req["zoneID"])
	}
	all := strings.ReplaceAll(strings.Join(slicesConcat(f.pages), ","), "{{BASE}}", f.srv.URL)
	if api == "lookup" {
		var recs []struct {
			RecordName string `json:"recordName"`
		}
		_ = json.Unmarshal(req["records"], &recs)
		var all2 struct{ R []ckRecord }
		_ = json.Unmarshal([]byte(`{"R":[`+all+`]}`), &all2)
		for _, rec := range all2.R {
			if len(recs) == 1 && rec.RecordName == recs[0].RecordName {
				out, _ := json.Marshal(map[string]any{"records": []any{rec}})
				_, _ = w.Write(out)
				return
			}
		}
		_, _ = io.WriteString(w, `{"records":[{"recordName":"x","serverErrorCode":"NOT_FOUND"}]}`)
		return
	}
	page := 0
	if m := req["continuationMarker"]; m != nil {
		var s string
		_ = json.Unmarshal(m, &s)
		page, _ = strconv.Atoi(s)
	}
	body := `{"records":[` + strings.ReplaceAll(strings.Join(f.pages[page], ","), "{{BASE}}", f.srv.URL) + `]`
	if page+1 < len(f.pages) {
		body += fmt.Sprintf(`,"continuationMarker":"%d"`, page+1)
	}
	_, _ = io.WriteString(w, body+"}")
}

func slicesConcat(pages [][]string) []string {
	var out []string
	for _, p := range pages {
		out = append(out, p...)
	}
	return out
}

// ckTest is an album against a fakeCloudKit, with a fake clock and captured
// logs. At the end of the test it checks the logs hold no secret.
type ckTest struct {
	t     *testing.T
	ck    *fakeCloudKit
	album *ICloudAlbum
	clock *fakeClock
	logs  *syncBuffer
}

func newCKTest(t *testing.T) *ckTest {
	t.Helper()
	logs := &syncBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	ct := &ckTest{t: t, ck: newFakeCloudKit(t), clock: &fakeClock{t: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}, logs: logs}
	ct.ck.pages = standardPages()
	ct.album = NewICloudSharedAlbum(testToken, "frames.test.photos[0]", http.DefaultClient)
	ct.album.baseURL = ct.ck.srv.URL
	ct.album.now = ct.clock.now
	t.Cleanup(func() {
		for _, s := range []string{ct.logs.String(), ct.album.String()} {
			ct.noSecret(s)
		}
	})
	return ct
}

func (ct *ckTest) noSecret(s string) {
	ct.t.Helper()
	for _, secret := range []string{testToken, ckAccessToken, "ACCESS%2Bs3cr3t"} {
		if strings.Contains(s, secret) {
			ct.t.Errorf("%q contains a secret", s)
		}
	}
}

func (ct *ckTest) fetch() []Photo {
	ct.t.Helper()
	name, ps, err := ct.album.fetchList(context.Background())
	if err != nil {
		ct.noSecret(err.Error())
		ct.t.Fatalf("fetchList: %v", err)
	}
	if name != "Family" {
		ct.t.Errorf("title = %q", name)
	}
	return ps
}

func TestICloudSharedList(t *testing.T) {
	ct := newCKTest(t)
	ps, err := ct.album.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		name, fp string
		taken    time.Time
		size     image.Point
	}
	var got []row
	for _, p := range ps {
		got = append(got, row{p.Name, p.Fingerprint, p.Taken, p.Size})
	}
	want := []row{
		{"M/heic+1", "icloud:medsum1", time.UnixMilli(1788197448393).UTC(), image.Pt(1536, 2048)},
		{"M/jpeg2", "icloud:origsum2", time.UnixMilli(1788197449000).UTC(), image.Pt(1536, 2048)},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("listing:\n got %v\nwant %v", got, want)
	}
	if ct.ck.count("query") != 2 || ct.ck.count("resolve") != 1 {
		t.Errorf("hits = %v", ct.ck.hits)
	}
	if s := ct.album.String(); s != `iCloud album "Family" (frames.test.photos[0])` {
		t.Errorf("String = %q", s)
	}
}

func TestICloudSharedOpen(t *testing.T) {
	ct := newCKTest(t)
	ps := ct.fetch()
	for _, p := range ps {
		rc, err := ct.album.Open(context.Background(), p)
		if err != nil {
			ct.noSecret(err.Error())
			t.Fatalf("Open %s: %v", p.Name, err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if want := "bytes of " + strings.TrimPrefix(p.Fingerprint, "icloud:"); string(b) != want {
			t.Errorf("Open %s = %q, want %q", p.Name, b, want)
		}
	}
	if ct.ck.count("lookup") != 2 || ct.ck.count("resolve") != 1 {
		t.Errorf("hits = %v", ct.ck.hits)
	}
	_, err := ct.album.Open(context.Background(), Photo{Source: ct.album, Name: "M/gone", Fingerprint: "icloud:x"})
	if err == nil || !strings.Contains(err.Error(), "no longer") {
		t.Errorf("Open of a removed photo: %v", err)
	}
}

func TestICloudSharedTokenExpires(t *testing.T) {
	ct := newCKTest(t)
	ct.fetch()
	ct.clock.add(10 * time.Minute)
	ct.fetch()
	if n := ct.ck.count("resolve"); n != 1 {
		t.Errorf("resolved %d times within the token's life", n)
	}
	ct.ck.set(func(f *fakeCloudKit) { f.token = ckAccessToken + "2" })
	ct.clock.add(10 * time.Minute) // past 20 min less the margin
	ct.fetch()
	if n := ct.ck.count("resolve"); n != 2 {
		t.Errorf("resolved %d times, want a fresh token after expiry", n)
	}
}

func TestICloudSharedTokenRefused(t *testing.T) {
	ct := newCKTest(t)
	ct.fetch()
	// The server stops honouring the token early: one re-resolve and retry.
	ct.ck.set(func(f *fakeCloudKit) { f.token = ckAccessToken + "2" })
	ct.fetch()
	if n := ct.ck.count("resolve"); n != 2 {
		t.Errorf("resolved %d times, want 2", n)
	}
	// Refused even when fresh: an error, without a retry loop.
	ct.ck.set(func(f *fakeCloudKit) { f.refuse = true })
	_, _, err := ct.album.fetchList(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("err = %v, want HTTP 401", err)
	}
	ct.noSecret(err.Error())
	if n := ct.ck.count("resolve"); n != 3 {
		t.Errorf("resolved %d times, want 3", n)
	}
}

func TestICloudSharedResolveError(t *testing.T) {
	ct := newCKTest(t)
	ct.ck.set(func(f *fakeCloudKit) { f.resolved = "NOT_FOUND" })
	_, err := ct.album.List(context.Background())
	if err == nil || !strings.Contains(err.Error(), "NOT_FOUND") {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
	ct.noSecret(err.Error())
}

func TestICloudSharedNetworkErrorRedacted(t *testing.T) {
	ct := newCKTest(t)
	ct.fetch()
	ct.ck.srv.Close() // the session points here: every call now fails
	_, _, err := ct.album.fetchList(context.Background())
	if err == nil {
		t.Fatal("fetchList ok with the server down")
	}
	ct.noSecret(err.Error())
}

func TestICloudSharedBadPartition(t *testing.T) {
	for _, host := range []string{"ftp://example.com", "http://example.com/path", "http://bad host", "nonsense"} {
		ct := newCKTest(t)
		ct.ck.set(func(f *fakeCloudKit) { f.host = host })
		_, _, err := ct.album.fetchList(context.Background())
		if err == nil || !strings.Contains(err.Error(), "unusable database host") {
			t.Errorf("partition %q: err = %v", host, err)
		}
		if n := ct.ck.count("query"); n != 0 {
			t.Errorf("partition %q: queried it %d times", host, n)
		}
	}
}

func TestICloudSharedListMetric(t *testing.T) {
	ct := newCKTest(t)
	ok, failed := albumListCount("frames.test.photos[0]", "cloudkit", "ok"), albumListCount("frames.test.photos[0]", "cloudkit", "error")
	if _, err := ct.album.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	ct.clock.add(2 * time.Hour)
	ct.ck.set(func(f *fakeCloudKit) { f.resolved = "NOT_FOUND" })
	ct.album.ck = nil // resolve again, and fail
	ct.album.Warm(context.Background())
	if d := albumListCount("frames.test.photos[0]", "cloudkit", "ok") - ok; d != 1 {
		t.Errorf("ok listings rose by %d, want 1", d)
	}
	if d := albumListCount("frames.test.photos[0]", "cloudkit", "error") - failed; d != 1 {
		t.Errorf("failed listings rose by %d, want 1", d)
	}
}
