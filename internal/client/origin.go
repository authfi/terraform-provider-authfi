package client

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	// maxBody bounds every response body the provider reads.
	maxBody = 4 << 20
	// EnvProd and EnvNonProd are the two environments a project lives in.
	EnvProd    = "prod"
	EnvNonProd = "np"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// isLoopback reports whether host names this machine, the only place plain http is accepted.
func isLoopback(host string) bool {
	h := strings.ToLower(host)
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ValidateEndpoint returns raw as a clean origin: https, a host, no credentials, path, query or fragment. Plain http is
// accepted for localhost and 127.0.0.1 only.
func ValidateEndpoint(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", errors.New("the endpoint must be an https URL such as https://acme.authfi.io")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return "", errors.New("the endpoint must use https")
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the endpoint must be an origin only: scheme and host")
	}
	return u.Scheme + "://" + u.Host, nil
}

// ResolveOrigin returns the origin of the project: endpoint when given, else https://<project>.authfi.io for prod or
// https://<project>.np.authfi.io for np.
func ResolveOrigin(project, environment, endpoint string) (string, error) {
	if strings.TrimSpace(endpoint) != "" {
		return ValidateEndpoint(endpoint)
	}
	if project == "" {
		return "", errors.New("set project (or AUTHFI_PROJECT) to your project's slug, or set endpoint")
	}
	if !slugPattern.MatchString(project) {
		return "", fmt.Errorf("project %q is not a valid project slug", project)
	}
	switch environment {
	case "", EnvProd:
		return "https://" + project + ".authfi.io", nil
	case EnvNonProd:
		return "https://" + project + ".np.authfi.io", nil
	}
	return "", fmt.Errorf("environment must be %q or %q", EnvProd, EnvNonProd)
}

// guardTransport refuses any request that is not https, except plain http to this machine.
type guardTransport struct{ next http.RoundTripper }

func (g guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" && !(r.URL.Scheme == "http" && isLoopback(r.URL.Hostname())) {
		return nil, errors.New("refusing a request that is not https")
	}
	return g.next.RoundTrip(r)
}

// NewHTTPClient returns the one HTTP client the provider uses: https only, no redirects, bounded time.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: guardTransport{next: http.DefaultTransport},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("refusing to follow a redirect")
		},
	}
}
