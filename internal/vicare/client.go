// Package vicare is a client for the Viessmann ViCare API. It logs in with the
// credentials of a developer portal client, like PyViCare does.
package vicare

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultAuthURL  = "https://iam.viessmann-climatesolutions.com/idp/v3/authorize"
	defaultTokenURL = "https://iam.viessmann-climatesolutions.com/idp/v3/token"
	defaultAPIURL   = "https://api.viessmann-climatesolutions.com/iot/v2"

	// GatewayDeviceID is the device ID of the gateway's own features, which come without one.
	GatewayDeviceID = "gateway"

	redirectURI = "vicare://oauth-callback/everest"
	scope       = "IoT User"

	// a token this close to its expiry counts as expired
	expiryLeeway = 60 * time.Second
)

var (
	// ErrUnknownClientID means the IAM rejected the client ID.
	ErrUnknownClientID = errors.New("unknown client ID")
	// ErrInvalidCredentials means the login returned no authorization code: a wrong
	// password, a missing redirect URI on the client, or reCAPTCHA enabled on it.
	ErrInvalidCredentials = errors.New("invalid credentials")
)

// supportedDeviceTypes are the device types PyViCare exports.
var supportedDeviceTypes = []string{
	"heating", "zigbee", "vitoconnect", "electricityStorage",
	"tcu", "ventilation", "roomControl", "systemController",
	"outdoorUnit", "WaterSoftener",
}

// Options configure a Client. The URLs default to the Viessmann ones.
type Options struct {
	ClientID  string
	Username  string
	Password  string
	TokenFile string // empty: keep the token only in memory

	AuthURL    string
	TokenURL   string
	APIURL     string
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Client calls the ViCare API. It logs in on the first call, reuses the token
// stored in TokenFile, and logs in again when the token has expired.
type Client struct {
	opts   Options
	http   *http.Client
	logger *slog.Logger

	mu    sync.Mutex
	token *token
	// whether TokenFile was read already
	restored bool
}

// NewClient returns a client that logs in with opts on its first call.
func NewClient(opts Options) *Client {
	if opts.AuthURL == "" {
		opts.AuthURL = defaultAuthURL
	}
	if opts.TokenURL == "" {
		opts.TokenURL = defaultTokenURL
	}
	if opts.APIURL == "" {
		opts.APIURL = defaultAPIURL
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		// PyViCare's timeout for API calls
		httpClient = &http.Client{Timeout: 31 * time.Second}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{opts: opts, http: httpClient, logger: logger}
}

// Device is a device of a gateway.
type Device struct {
	InstallationID string
	GatewaySerial  string
	ID             string
	ModelID        string
	DeviceType     string
}

// Feature is one feature of a device, e.g. heating.boiler.temperature.
type Feature struct {
	Feature   string `json:"feature"`
	GatewayID string `json:"gatewayId"`
	// empty for the gateway's own features
	DeviceID   string              `json:"deviceId"`
	Properties map[string]Property `json:"properties"`
}

// Device returns the ID of the feature's device, GatewayDeviceID for the gateway's own features.
func (f Feature) Device() string {
	if f.DeviceID == "" {
		return GatewayDeviceID
	}
	return f.DeviceID
}

// Property is one property of a feature. Value is a float64, bool, string,
// []any or map[string]any, as decoded by encoding/json.
type Property struct {
	Value any    `json:"value"`
	Unit  string `json:"unit"`
}

// Devices returns the supported devices of all installations.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var installations []struct {
		ID       json.Number `json:"id"`
		Gateways []struct {
			Serial  string `json:"serial"`
			Devices []struct {
				ID         string `json:"id"`
				ModelID    string `json:"modelId"`
				DeviceType string `json:"deviceType"`
			} `json:"devices"`
		} `json:"gateways"`
	}
	if err := c.getJSON(ctx, "/equipment/installations?includeGateways=true", &installations); err != nil {
		return nil, fmt.Errorf("listing installations: %w", err)
	}

	var devices []Device
	for _, installation := range installations {
		for _, gateway := range installation.Gateways {
			for _, d := range gateway.Devices {
				c.logger.Info(fmt.Sprintf("Device found: %s (type=%s)", d.ModelID, d.DeviceType),
					"installation_id", installation.ID, "gateway_id", gateway.Serial, "device_id", d.ID)
				if !slices.Contains(supportedDeviceTypes, d.DeviceType) {
					continue
				}
				devices = append(devices, Device{
					InstallationID: installation.ID.String(),
					GatewaySerial:  gateway.Serial,
					ID:             d.ID,
					ModelID:        d.ModelID,
					DeviceType:     d.DeviceType,
				})
			}
		}
	}
	return devices, nil
}

// GatewayFeatures returns the features of all devices of a gateway with one API call.
func (c *Client) GatewayFeatures(ctx context.Context, installationID, gatewaySerial string) ([]Feature, error) {
	var features []Feature
	path := fmt.Sprintf("/features/installations/%s/gateways/%s/features?includeDevicesFeatures=true",
		url.PathEscape(installationID), url.PathEscape(gatewaySerial))
	if err := c.getJSON(ctx, path, &features); err != nil {
		return nil, err
	}
	return features, nil
}

// APIError is an API answer without data.
type APIError struct {
	HTTPStatus int
	StatusCode int    `json:"statusCode"`
	ErrorType  string `json:"errorType"`
	Message    string `json:"message"`
	Err        string `json:"error"`
}

func (e *APIError) Error() string {
	status := e.StatusCode
	if status == 0 {
		status = e.HTTPStatus
	}
	msg := fmt.Sprintf("API error %d %s", status, cmp.Or(e.Message, e.Err))
	if e.ErrorType != "" {
		msg += " (" + e.ErrorType + ")"
	}
	return msg
}

// getJSON calls the API path and decodes the data property of the answer into out.
func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	data, err := c.get(ctx, path, true)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding %s: %w", path, err)
	}
	return nil
}

func (c *Client) get(ctx context.Context, path string, retry bool) (json.RawMessage, error) {
	tok, err := c.validToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("logging in: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.opts.APIURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	c.logger.Debug("API answer", "path", path, "status", resp.StatusCode, "body", string(body))

	var answer struct {
		APIError
		Data json.RawMessage `json:"data"`
	}
	decodeErr := json.Unmarshal(body, &answer)

	// e.g. a token revoked or expired before its time: log in again once.
	// The API may report the rejection only in the body, with HTTP 200.
	rejected := resp.StatusCode == http.StatusUnauthorized ||
		answer.StatusCode == http.StatusUnauthorized || answer.Err == "EXPIRED TOKEN"
	if retry && rejected {
		c.logger.Info("Token rejected, logging in again")
		c.token = nil
		return c.get(ctx, path, false)
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decoding %s (HTTP %d): %w", path, resp.StatusCode, decodeErr)
	}
	answer.HTTPStatus = resp.StatusCode
	// the API also reports errors in the body, e.g. statusCode 503 with HTTP 200
	if resp.StatusCode < 200 || resp.StatusCode > 299 || answer.StatusCode >= 400 || answer.Data == nil {
		return nil, &answer.APIError
	}
	if string(answer.Data) == "null" {
		return nil, fmt.Errorf("%s: the answer has no data", path)
	}
	return answer.Data, nil
}

type token struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type,omitempty"`
	ExpiresIn   int64  `json:"expires_in,omitempty"`
	ExpiresAt   int64  `json:"expires_at"`
}

// expired reports whether the token expires within the leeway. A token
// without an expiry is used until the API rejects it.
func (t *token) expired() bool {
	return t.ExpiresAt != 0 && time.Now().Add(expiryLeeway).Unix() >= t.ExpiresAt
}

// validToken returns the current token, restored from the token file or from a new login.
func (c *Client) validToken(ctx context.Context) (*token, error) {
	if c.token == nil && !c.restored {
		c.restored = true
		c.token = c.restoreToken()
	}
	if c.token != nil && !c.token.expired() {
		return c.token, nil
	}
	if c.token != nil {
		c.logger.Info("Token expired, logging in again")
	}
	tok, err := c.login(ctx)
	if err != nil {
		return nil, err
	}
	c.token = tok
	c.storeToken(tok)
	return tok, nil
}

func (c *Client) restoreToken() *token {
	if c.opts.TokenFile == "" {
		return nil
	}
	data, err := os.ReadFile(c.opts.TokenFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		c.logger.Warn("Could not read the token file, logging in", "file", c.opts.TokenFile, "err", err)
		return nil
	}
	var tok token
	if err := json.Unmarshal(data, &tok); err != nil || tok.AccessToken == "" {
		// e.g. the pickled token of the Python exporter
		c.logger.Warn("Could not restore the token, logging in", "file", c.opts.TokenFile)
		return nil
	}
	// the file holds a token with access to the account
	if err := os.Chmod(c.opts.TokenFile, 0o600); err != nil {
		c.logger.Warn("Could not restrict the token file to its owner", "file", c.opts.TokenFile, "err", err)
	}
	c.logger.Info("Token restored from file", "file", c.opts.TokenFile)
	return &tok
}

func (c *Client) storeToken(tok *token) {
	if c.opts.TokenFile == "" {
		return
	}
	data, err := json.Marshal(tok)
	if err == nil {
		err = replaceFile(c.opts.TokenFile, data)
	}
	if err != nil {
		// the token still works, it just isn't reused after a restart
		c.logger.Warn("Could not store the token, keeping it in memory", "file", c.opts.TokenFile, "err", err)
		return
	}
	c.logger.Info("Token stored", "file", c.opts.TokenFile)
}

// replaceFile writes data to a new file readable only by its owner and renames it
// over path, so the token never lands in an existing file others may read. It
// fails where path can't be replaced, e.g. a bind-mounted file.
func replaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // fails after the rename, which is fine
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// login runs the OAuth authorization code flow with PKCE, authenticating with
// the username and password via HTTP basic auth instead of a browser.
func (c *Client) login(ctx context.Context) (*token, error) {
	verifier := rand.Text() + rand.Text() // 52 characters, within RFC 7636's 43 to 128
	sum := sha256.Sum256([]byte(verifier))
	state := rand.Text()

	query := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.opts.ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {scope},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.opts.AuthURL+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.opts.Username, c.opts.Password)

	// the code comes in the Location header of the redirect to the app
	noRedirect := *c.http
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		// without the URL: its query holds the client ID
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("authorizing: %w", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("reading the authorization answer: %w", err)
	}

	if resp.StatusCode >= http.StatusInternalServerError {
		return nil, fmt.Errorf("authorizing: HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("%w: %s", ErrUnknownClientID, strings.TrimSpace(string(body)))
	}
	location := resp.Header.Get("Location")
	if location == "" {
		return nil, fmt.Errorf("%w: no authorization code in the answer (HTTP %d)", ErrInvalidCredentials, resp.StatusCode)
	}
	redirect, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("%w: parsing the redirect: %w", ErrInvalidCredentials, err)
	}
	params := redirect.Query()
	if e := params.Get("error"); e != "" {
		return nil, fmt.Errorf("%w: %s %s", ErrInvalidCredentials, e, params.Get("error_description"))
	}
	if params.Get("state") != state {
		return nil, fmt.Errorf("%w: the redirect has the wrong state", ErrInvalidCredentials)
	}
	if params.Get("code") == "" {
		return nil, fmt.Errorf("%w: no authorization code in the redirect", ErrInvalidCredentials)
	}

	return c.exchangeCode(ctx, params.Get("code"), verifier)
}

func (c *Client) exchangeCode(ctx context.Context, code, verifier string) (*token, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {c.opts.ClientID},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.opts.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching the token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading the token: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching the token: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var tok token
	if err := json.Unmarshal(body, &tok); err != nil {
		return nil, fmt.Errorf("decoding the token: %w", err)
	}
	if tok.AccessToken == "" {
		return nil, errors.New("the token answer has no access token")
	}
	if tok.ExpiresIn > 0 {
		tok.ExpiresAt = time.Now().Unix() + tok.ExpiresIn
	}
	c.logger.Info("New token created", "expires_in", time.Duration(tok.ExpiresIn)*time.Second)
	return &tok, nil
}
