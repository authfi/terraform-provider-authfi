package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const (
	jwtBearerGrant = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	// refreshWindow is how close to expiry a cached token is replaced.
	refreshWindow = 60 * time.Second
	maxMessage    = 300
)

// Config is what the client needs to talk to one project.
type Config struct {
	Origin   string
	Project  string
	ClientID string
	Version  string
	OIDC     OIDCSource
	HTTP     *http.Client
	Now      func() time.Time
}

// Session exchanges the CI token for an access token once and keeps it in memory only, replacing it when it is within
// a minute of expiry.
type Session struct {
	cfg Config
	hc  *http.Client
	now func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// NewSession returns a session over cfg.
func NewSession(cfg Config) *Session {
	s := &Session{cfg: cfg, hc: cfg.HTTP, now: cfg.Now}
	if s.hc == nil {
		s.hc = NewHTTPClient()
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// UserAgent is sent on every request.
func (s *Session) UserAgent() string {
	v := s.cfg.Version
	if v == "" {
		v = "dev"
	}
	return "terraform-provider-authfi/" + v
}

// Token returns a valid access token, exchanging a freshly fetched CI token when none is cached or it is about to expire.
func (s *Session) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && s.expires.Sub(s.now()) > refreshWindow {
		return s.token, nil
	}
	assertion, err := s.cfg.OIDC.Token(ctx)
	if err != nil {
		return "", err
	}
	tok, ttl, err := s.exchange(ctx, assertion)
	if err != nil {
		return "", err
	}
	s.token, s.expires = tok, s.now().Add(ttl)
	tflog.Debug(ctx, "exchanged the CI token for an access token", map[string]any{"expires_in_seconds": int(ttl.Seconds())})
	return tok, nil
}

func (s *Session) exchange(ctx context.Context, assertion string) (string, time.Duration, error) {
	form := url.Values{
		"grant_type": {jwtBearerGrant},
		"client_id":  {s.cfg.ClientID},
		"assertion":  {assertion},
		"resource":   {s.cfg.Origin + "/apis"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Origin+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, errors.New("could not build the sign-in request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", s.UserAgent())
	resp, err := s.hc.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("sign-in request failed: %s", transportReason(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", 0, errors.New("sign-in response could not be read")
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("sign-in was refused (status %d)%s", resp.StatusCode, serverReason(body, assertion))
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" || out.ExpiresIn <= 0 {
		return "", 0, errors.New("sign-in response was not understood")
	}
	return out.AccessToken, time.Duration(out.ExpiresIn) * time.Second, nil
}

// transportReason names a transport failure without the request URL, which a library may include with its query.
func transportReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

// serverReason renders the server's error code and message, with every given secret removed and the length bounded.
func serverReason(body []byte, secrets ...string) string {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(body, &e) != nil || (e.Error == "" && e.Description == "") {
		return ""
	}
	msg := strings.TrimSpace(e.Error + ": " + e.Description)
	for _, sec := range secrets {
		if sec != "" {
			msg = strings.ReplaceAll(msg, sec, "[removed]")
		}
	}
	if len(msg) > maxMessage {
		msg = msg[:maxMessage] + "..."
	}
	return ": " + msg
}
