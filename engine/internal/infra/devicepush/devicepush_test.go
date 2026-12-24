package devicepush

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

type got struct {
	path   string
	header http.Header
	body   map[string]any
}

// service is a fake push service that answers with status and body.
func service(t *testing.T, status *int, body *string) (*httptest.Server, *[]got) {
	t.Helper()
	var all []got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"access_token":"google-token","token_type":"Bearer","expires_in":3600}`)
			return
		}
		g := got{path: r.URL.Path, header: r.Header}
		if err := json.NewDecoder(r.Body).Decode(&g.body); err != nil {
			t.Error(err)
		}
		all = append(all, g)
		w.WriteHeader(*status)
		io.WriteString(w, *body)
	}))
	t.Cleanup(srv.Close)
	return srv, &all
}

func keyFile(t *testing.T, key any) (path string, raw []byte) {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	raw = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	path = filepath.Join(t.TempDir(), "key.p8")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, raw
}

func TestAPNs(t *testing.T) {
	status, answer := 200, ""
	srv, all := service(t, &status, &answer)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	path, _ := keyFile(t, key)
	opened, err := Open(t.Context(), Config{Drivers: []string{"apns"}, APNs: APNsConfig{KeyFile: path, KeyID: "KEY", TeamID: "TEAM", Topic: "org.example"}})
	if err != nil {
		t.Fatal(err)
	}
	a := opened.(router)[APNS].(*apns)
	if a.url != apnsProduction {
		t.Errorf("url: %s", a.url)
	}
	now := time.Now()
	a.url, a.now = srv.URL, func() time.Time { return now }

	send := func(to Target, p Push) got {
		t.Helper()
		if err := opened.Send(t.Context(), to, p); err != nil {
			t.Fatal(err)
		}
		return (*all)[len(*all)-1]
	}
	check := func(g got, topic, kind, priority, collapse string, body map[string]any) {
		t.Helper()
		if g.path != "/3/device/abc" || g.header.Get("apns-topic") != topic || g.header.Get("apns-push-type") != kind ||
			g.header.Get("apns-priority") != priority || g.header.Get("apns-collapse-id") != collapse {
			t.Errorf("sent to %s with %v", g.path, g.header)
		}
		if !reflect.DeepEqual(g.body, body) {
			t.Errorf("body: %v", g.body)
		}
	}

	files := send(Target{APNS, FileProvider, "abc", "account-1"}, Push{Kind: Wake, Replaces: "d1", Data: map[string]string{"x": "y"}})
	check(files, "org.example.pushkit.fileprovider", "fileprovider", "10", "d1",
		map[string]any{"container-identifier": "NSFileProviderWorkingSetContainerItemIdentifier", "domain": "account-1"})
	shown := send(Target{APNS, App, "abc", ""}, Push{Kind: Show, Title: "T", Body: "B", Data: map[string]string{"x": "y"}})
	check(shown, "org.example", "alert", "10", "",
		map[string]any{"x": "y", "aps": map[string]any{"sound": "default", "alert": map[string]any{"title": "T", "body": "B"}}})
	check(send(Target{APNS, App, "abc", ""}, Push{Kind: Wake}), "org.example", "background", "5", "",
		map[string]any{"aps": map[string]any{"content-available": 1.0}})

	// Apple refuses a sign-in that is renewed too often or too late.
	signIn := shown.header.Get("authorization")
	if signIn != files.header.Get("authorization") {
		t.Error("signed in twice")
	}
	parsed, err := jwt.ParseSigned(strings.TrimPrefix(signIn, "bearer "), []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		t.Fatal(err)
	}
	var claims jwt.Claims
	if err := parsed.Claims(&key.PublicKey, &claims); err != nil || claims.Issuer != "TEAM" || parsed.Headers[0].KeyID != "KEY" {
		t.Errorf("signed in with %+v, %v", claims, err)
	}
	now = now.Add(apnsSignInAge)
	if again := send(Target{APNS, App, "abc", ""}, Push{Kind: Wake}); again.header.Get("authorization") == signIn {
		t.Error("kept an old sign-in")
	}

	for _, c := range []struct {
		status int
		answer string
		gone   bool
	}{
		{410, `{"reason":"Unregistered"}`, true},
		{400, `{"reason":"BadDeviceToken"}`, true},
		{400, `{"reason":"BadTopic"}`, false},
		{503, ``, false},
	} {
		status, answer = c.status, c.answer
		if err := opened.Send(t.Context(), Target{APNS, App, "abc", ""}, Push{}); err == nil || errors.Is(err, ErrGone) != c.gone {
			t.Errorf("%d %s: %v", c.status, c.answer, err)
		}
	}
}

func TestFCM(t *testing.T) {
	status, answer := 200, "{}"
	srv, all := service(t, &status, &answer)
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	_, raw := keyFile(t, key)
	account, _ := json.Marshal(serviceAccount{Project: "p1", Email: "e@x", PrivateKey: string(raw), KeyID: "k", TokenURL: srv.URL + "/token"})
	path := filepath.Join(t.TempDir(), "account.json")
	if err := os.WriteFile(path, account, 0o600); err != nil {
		t.Fatal(err)
	}
	opened, err := Open(t.Context(), Config{Drivers: []string{"fcm"}, FCM: FCMConfig{CredentialsFile: path}})
	if err != nil {
		t.Fatal(err)
	}
	f := opened.(router)[FCM].(*fcm)
	if f.url != "https://fcm.googleapis.com/v1/projects/p1/messages:send" {
		t.Errorf("url: %s", f.url)
	}
	f.url = srv.URL + "/send"
	to := Target{Transport: FCM, Purpose: App, Token: "abc"}
	if err := opened.Send(t.Context(), to, Push{Kind: Wake, Replaces: "d1", Data: map[string]string{"x": "y"}}); err != nil {
		t.Fatal(err)
	}
	if err := opened.Send(t.Context(), to, Push{Kind: Show, Title: "T", Body: "B"}); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"message": map[string]any{"token": "abc", "data": map[string]any{"x": "y"},
			"android": map[string]any{"priority": "NORMAL", "ttl": "86400s", "collapse_key": "d1"}}},
		{"message": map[string]any{"token": "abc", "notification": map[string]any{"title": "T", "body": "B"},
			"android": map[string]any{"priority": "HIGH", "ttl": "86400s"}}},
	}
	for i, g := range *all {
		if g.header.Get("Authorization") != "Bearer google-token" || !reflect.DeepEqual(g.body, want[i]) {
			t.Errorf("sent %v with %v", g.body, g.header)
		}
	}

	for _, c := range []struct {
		status int
		answer string
		gone   bool
	}{
		{404, `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`, true},
		{403, `{"error":{"status":"PERMISSION_DENIED","details":[{"errorCode":"SENDER_ID_MISMATCH"}]}}`, true},
		// The project is wrong, and not the token.
		{404, `{"error":{"status":"NOT_FOUND"}}`, false},
		{503, `{"error":{"status":"UNAVAILABLE"}}`, false},
	} {
		status, answer = c.status, c.answer
		if err := opened.Send(t.Context(), to, Push{}); err == nil || errors.Is(err, ErrGone) != c.gone {
			t.Errorf("%d %s: %v", c.status, c.answer, err)
		}
	}
}

func TestConfig(t *testing.T) {
	if s, err := Open(context.Background(), Config{}); s != nil || err != nil || (Config{}).Enabled() || len((Config{}).Check()) > 0 {
		t.Errorf("without drivers: %v, %v", s, err)
	}
	for _, c := range []struct {
		names []string
		want  string
	}{
		{[]string{"pigeon"}, "DEVICEPUSH_DRIVERS=pigeon isn't known"},
		{[]string{"apns"}, "APNS_KEY_FILE is not set"},
		{[]string{"apns", " FCM "}, "FCM_CREDENTIALS_FILE is not set"},
	} {
		if got := strings.Join((Config{Drivers: c.names}).Check(), "\n"); !strings.Contains(got, c.want) {
			t.Errorf("%v: %s", c.names, got)
		}
	}
	bad := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(bad, []byte("nothing"), 0o600); err != nil {
		t.Fatal(err)
	}
	problems := Config{Drivers: []string{"apns", "fcm"}, APNs: APNsConfig{bad, "k", "t", "o", false}, FCM: FCMConfig{bad}}.Check()
	if len(problems) != 2 {
		t.Errorf("bad files: %q", problems)
	}
}
