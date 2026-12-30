package vicare

import (
	"cmp"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeViessmann is a minimal Viessmann IAM and IoT API.
type fakeViessmann struct {
	t *testing.T

	mu        sync.Mutex
	logins    int
	apiCalls  []string
	challenge string
	state     string
	// tokens the API accepts
	valid map[string]bool
	// authorize answers with this status and without Location if not 0
	authorizeStatus int
	// the API answers a rejected token with this body
	rejectedBody string
	// rejectedStatus is the HTTP status of a rejection, 401 by default
	rejectedStatus int
	features       string
}

func newFakeViessmann(t *testing.T) (*fakeViessmann, *httptest.Server) {
	f := &fakeViessmann{t: t, valid: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeViessmann) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/idp/v3/authorize":
		f.authorize(w, r)
	case "/idp/v3/token":
		f.token(w, r)
	default:
		f.api(w, r)
	}
}

func (f *fakeViessmann) authorize(w http.ResponseWriter, r *http.Request) {
	if f.authorizeStatus != 0 {
		w.WriteHeader(f.authorizeStatus)
		_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
		return
	}
	user, password, ok := r.BasicAuth()
	q := r.URL.Query()
	if r.Method != http.MethodPost || !ok || user != "user@example.com" || password != "secret" {
		f.t.Errorf("authorize: method %s, basic auth %q %q", r.Method, user, password)
	}
	want := map[string]string{
		"response_type":         "code",
		"client_id":             "client",
		"redirect_uri":          "vicare://oauth-callback/everest",
		"scope":                 "IoT User",
		"code_challenge_method": "S256",
	}
	for key, value := range want {
		if q.Get(key) != value {
			f.t.Errorf("authorize: %s = %q, want %q", key, q.Get(key), value)
		}
	}
	f.challenge, f.state = q.Get("code_challenge"), q.Get("state")
	w.Header().Set("Location", "vicare://oauth-callback/everest?code=the-code&state="+url.QueryEscape(f.state))
	w.WriteHeader(http.StatusFound)
}

func (f *fakeViessmann) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		f.t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
		f.t.Errorf("token: code_verifier doesn't match the code_challenge")
	}
	if r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code") != "the-code" ||
		r.PostForm.Get("client_id") != "client" || r.PostForm.Get("redirect_uri") != "vicare://oauth-callback/everest" {
		f.t.Errorf("token: form = %v", r.PostForm)
	}
	f.logins++
	token := fmt.Sprintf("token-%d", f.logins)
	f.valid[token] = true
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, token)
}

func (f *fakeViessmann) api(w http.ResponseWriter, r *http.Request) {
	f.apiCalls = append(f.apiCalls, r.URL.RequestURI())
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !f.valid[token] {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(cmp.Or(f.rejectedStatus, http.StatusUnauthorized))
		_, _ = io.WriteString(w, cmp.Or(f.rejectedBody, `{"statusCode":401,"error":"EXPIRED TOKEN"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/iot/v2/equipment/installations":
		_, _ = io.WriteString(w, `{"data":[{"id":123,"gateways":[{"serial":"7571","devices":[
			{"id":"gateway","modelId":"TCU300","status":"online","deviceType":"tcu","roles":[]},
			{"id":"0","modelId":"E3_Vitodens","status":"online","deviceType":"heating","roles":[]},
			{"id":"zigbee-1","modelId":"E3_TRV","status":"online","deviceType":"zigbee","roles":[]},
			{"id":"x","modelId":"Unknown","status":"online","deviceType":"toaster","roles":[]}]}]}]}`)
	case "/iot/v2/features/installations/123/gateways/7571/features":
		_, _ = io.WriteString(w, f.features)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"statusCode":404,"errorType":"NOT_FOUND","message":"DEVICE_NOT_FOUND"}`)
	}
}

func newClient(t *testing.T, srv *httptest.Server, tokenFile string) *Client {
	t.Helper()
	return NewClient(Options{
		ClientID:  "client",
		Username:  "user@example.com",
		Password:  "secret",
		TokenFile: tokenFile,
		AuthURL:   srv.URL + "/idp/v3/authorize",
		TokenURL:  srv.URL + "/idp/v3/token",
		APIURL:    srv.URL + "/iot/v2",
		Logger:    slog.New(slog.DiscardHandler),
	})
}

func writeToken(t *testing.T, path, token string, expiresAt time.Time) {
	t.Helper()
	data := fmt.Sprintf(`{"access_token":%q,"token_type":"Bearer","expires_at":%d}`, token, expiresAt.Unix())
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDevicesLogsInAndListsSupportedDevices(t *testing.T) {
	fake, srv := newFakeViessmann(t)
	tokenFile := filepath.Join(t.TempDir(), "token")

	devices, err := newClient(t, srv, tokenFile).Devices(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var ids []string
	for _, d := range devices {
		if d.InstallationID != "123" || d.GatewaySerial != "7571" {
			t.Errorf("device %s: installation %q, gateway %q", d.ID, d.InstallationID, d.GatewaySerial)
		}
		ids = append(ids, d.ID)
	}
	if got := strings.Join(ids, ","); got != "gateway,0,zigbee-1" {
		t.Errorf("devices = %s, want gateway,0,zigbee-1", got)
	}
	if fake.logins != 1 {
		t.Errorf("logins = %d, want 1", fake.logins)
	}
	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatalf("token file not written: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestStoredTokenIsReused(t *testing.T) {
	fake, srv := newFakeViessmann(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeToken(t, tokenFile, "stored", time.Now().Add(time.Hour))
	fake.valid["stored"] = true

	if _, err := newClient(t, srv, tokenFile).Devices(t.Context()); err != nil {
		t.Fatal(err)
	}

	if fake.logins != 0 {
		t.Errorf("logins = %d, want the stored token to be used", fake.logins)
	}
}

func TestNewLoginWhenTheStoredTokenCannotBeUsed(t *testing.T) {
	tests := map[string]func(t *testing.T, fake *fakeViessmann, path string){
		"token file from the Python exporter": func(t *testing.T, _ *fakeViessmann, path string) {
			// PyViCare pickled the token
			if err := os.WriteFile(path, []byte("\x80\x04\x95\x10\x00}q\x00."), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"expired token": func(t *testing.T, fake *fakeViessmann, path string) {
			writeToken(t, path, "expired", time.Now().Add(-time.Minute))
			fake.valid["expired"] = true
		},
		"token rejected by the API": func(t *testing.T, _ *fakeViessmann, path string) {
			writeToken(t, path, "revoked", time.Now().Add(time.Hour))
		},
		"token rejected without a JSON answer": func(t *testing.T, fake *fakeViessmann, path string) {
			writeToken(t, path, "revoked", time.Now().Add(time.Hour))
			fake.rejectedBody = "<html>Unauthorized</html>"
		},
		"token rejected only in the answer's body": func(t *testing.T, fake *fakeViessmann, path string) {
			writeToken(t, path, "revoked", time.Now().Add(time.Hour))
			fake.rejectedStatus = http.StatusOK
			fake.rejectedBody = `{"statusCode":401,"error":"UNAUTHORIZED"}`
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			fake, srv := newFakeViessmann(t)
			tokenFile := filepath.Join(t.TempDir(), "token")
			setup(t, fake, tokenFile)

			if _, err := newClient(t, srv, tokenFile).Devices(t.Context()); err != nil {
				t.Fatal(err)
			}

			if fake.logins != 1 {
				t.Errorf("logins = %d, want 1", fake.logins)
			}
			data, err := os.ReadFile(tokenFile)
			if err != nil {
				t.Fatal(err)
			}
			var stored struct {
				AccessToken string `json:"access_token"`
			}
			if err := json.Unmarshal(data, &stored); err != nil || stored.AccessToken != "token-1" {
				t.Errorf("token file = %s, want the new token", data)
			}
		})
	}
}

func TestRestoredTokenFileIsRestrictedToTheOwner(t *testing.T) {
	fake, srv := newFakeViessmann(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	writeToken(t, tokenFile, "stored", time.Now().Add(time.Hour))
	if err := os.Chmod(tokenFile, 0o644); err != nil {
		t.Fatal(err)
	}
	fake.valid["stored"] = true

	if _, err := newClient(t, srv, tokenFile).Devices(t.Context()); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v, want 0600", info.Mode().Perm())
	}
	if fake.logins != 0 {
		t.Errorf("logins = %d, want the stored token to be used", fake.logins)
	}
}

// A new token never lands in an existing file others may read: the file is replaced.
func TestNewTokenReplacesAnExposedTokenFile(t *testing.T) {
	_, srv := newFakeViessmann(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("not a token"), 0o644); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })

	if _, err := newClient(t, srv, tokenFile).Devices(t.Context()); err != nil {
		t.Fatal(err)
	}

	seen, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(seen), "token-1") {
		t.Errorf("a reader of the old file sees the new token: %s", seen)
	}
	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestLoginErrors(t *testing.T) {
	tests := map[int]error{
		http.StatusUnauthorized: ErrUnknownClientID,
		http.StatusOK:           ErrInvalidCredentials,
	}
	for status, want := range tests {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fake, srv := newFakeViessmann(t)
			fake.authorizeStatus = status

			_, err := newClient(t, srv, filepath.Join(t.TempDir(), "token")).Devices(t.Context())

			if !errors.Is(err, want) {
				t.Errorf("Devices() error = %v, want %v", err, want)
			}
		})
	}
}

func TestLoginServerErrorIsNotReportedAsInvalidCredentials(t *testing.T) {
	fake, srv := newFakeViessmann(t)
	fake.authorizeStatus = http.StatusServiceUnavailable

	_, err := newClient(t, srv, filepath.Join(t.TempDir(), "token")).Devices(t.Context())

	if err == nil || errors.Is(err, ErrInvalidCredentials) || !strings.Contains(err.Error(), "503") {
		t.Errorf("Devices() error = %v, want an HTTP 503 error", err)
	}
}

// The login URL carries the client ID, which the log shows only in part.
func TestUnreachableLoginServerErrorHasNoClientID(t *testing.T) {
	_, srv := newFakeViessmann(t)
	client := newClient(t, srv, filepath.Join(t.TempDir(), "token"))
	srv.Close()

	_, err := client.Devices(t.Context())

	if err == nil || strings.Contains(err.Error(), "client") {
		t.Errorf("Devices() error = %v, want one without the client ID", err)
	}
}

func TestGatewayFeatures(t *testing.T) {
	fake, srv := newFakeViessmann(t)
	fake.features = `{"data":[
		{"feature":"gateway.wifi","gatewayId":"7571","properties":{"strength":{"type":"number","value":-50,"unit":""}}},
		{"feature":"heating.boiler.temperature","gatewayId":"7571","deviceId":"0",
		 "properties":{"value":{"type":"number","value":50.5,"unit":"celsius"}}}]}`
	client := newClient(t, srv, filepath.Join(t.TempDir(), "token"))

	features, err := client.GatewayFeatures(t.Context(), "123", "7571")
	if err != nil {
		t.Fatal(err)
	}

	if got := fake.apiCalls[len(fake.apiCalls)-1]; got != "/iot/v2/features/installations/123/gateways/7571/features?includeDevicesFeatures=true" {
		t.Errorf("request = %s", got)
	}
	if len(features) != 2 {
		t.Fatalf("features = %+v, want 2", features)
	}
	boiler := features[1]
	if boiler.Feature != "heating.boiler.temperature" || boiler.GatewayID != "7571" || boiler.DeviceID != "0" {
		t.Errorf("feature = %+v", boiler)
	}
	if p := boiler.Properties["value"]; p.Value != 50.5 || p.Unit != "celsius" {
		t.Errorf("property = %+v, want 50.5 celsius", p)
	}
	if features[0].DeviceID != "" {
		t.Errorf("gateway feature device = %q, want none", features[0].DeviceID)
	}
}

func TestAPIErrors(t *testing.T) {
	tests := map[string]struct {
		installation, response, wantErr string
	}{
		"error answer without data": {"999", "", "404 DEVICE_NOT_FOUND"},
		"answer without data":       {"123", `{"statusCode":429,"errorType":"RATE_LIMIT_EXCEEDED","message":"limit"}`, "429 limit (RATE_LIMIT_EXCEEDED)"},
		"not JSON":                  {"123", `<html>Bad Gateway</html>`, "decoding"},
		"server error with data":    {"123", `{"statusCode":503,"message":"unavailable","data":null}`, "503 unavailable"},
		"null data":                 {"123", `{"data":null}`, "no data"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			fake, srv := newFakeViessmann(t)
			fake.features = tt.response

			_, err := newClient(t, srv, filepath.Join(t.TempDir(), "token")).GatewayFeatures(t.Context(), tt.installation, "7571")

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("GatewayFeatures() error = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}
