// Package gradescope is an unofficial Go client for Gradescope.
package gradescope

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is the public Gradescope origin.
const DefaultBaseURL = "https://www.gradescope.com"

var (
	ErrInvalidCredentials = errors.New("gradescope: invalid login credentials")
	ErrNotAuthenticated   = errors.New("gradescope: no active session")
	ErrForbidden          = errors.New("gradescope: access forbidden")
	ErrUnexpectedPage     = errors.New("gradescope: unexpected page format")
)

// HTTPError describes a failed request. Response bodies and query values are omitted.
type HTTPError struct {
	Method     string
	Path       string
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("gradescope: %s %s returned HTTP %d", e.Method, e.Path, e.StatusCode)
}

// Config configures the Gradescope origin and HTTP requests. Its zero value
// uses the public origin, a 30-second timeout, and the standard transport.
type Config struct {
	BaseURL   string
	Timeout   time.Duration
	Transport http.RoundTripper
}

// Client holds reusable configuration. It is safe for concurrent use.
type Client struct {
	origin    *url.URL
	timeout   time.Duration
	transport http.RoundTripper
}

// NewClient prepares a client without making any network requests.
func NewClient(config Config) (*Client, error) {
	baseURL := config.BaseURL
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	origin, err := url.Parse(baseURL)
	if err != nil || origin.Hostname() == "" || origin.User != nil ||
		(origin.Scheme != "https" && origin.Scheme != "http") ||
		(origin.Path != "" && origin.Path != "/") ||
		origin.ForceQuery || origin.RawQuery != "" || strings.Contains(baseURL, "#") {
		return nil, errors.New("gradescope: BaseURL must be an HTTP or HTTPS origin")
	}
	if config.Timeout < 0 {
		return nil, errors.New("gradescope: Timeout must be nonnegative")
	}
	if config.Timeout == 0 {
		config.Timeout = 30 * time.Second
	}
	return &Client{origin: origin, timeout: config.Timeout, transport: config.Transport}, nil
}

// Session authenticates requests for one account. Its cookie jar is private
// to this login. Multiple goroutines may use a Session concurrently.
type Session struct {
	state *sessionState
}

type sessionState struct {
	origin *url.URL
	mu     sync.RWMutex
	http   *http.Client
}

// Login signs in with Gradescope email and password and returns an independent
// session. Calling Login again never replaces an earlier session.
func (c *Client) Login(ctx context.Context, email, password string) (*Session, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return nil, errors.New("gradescope: email and password are required")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	httpClient := &http.Client{
		Jar:       jar,
		Timeout:   c.timeout,
		Transport: c.transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !sameOrigin(req.URL, c.origin) || len(via) >= 10 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	state := &sessionState{origin: c.origin, http: httpClient}
	home, err := state.request(ctx, http.MethodGet, "/", nil, nil)
	if err != nil {
		return nil, err
	}
	page, err := home.document()
	if err != nil {
		return nil, err
	}
	form := loginForm(page)
	if form == nil && home.url.Path != "/login" {
		home, err = state.request(ctx, http.MethodGet, "/login", nil, nil)
		if err != nil {
			return nil, err
		}
		page, err = home.document()
		if err != nil {
			return nil, err
		}
		form = loginForm(page)
	}
	token := form.first(withAttribute("input", "name", "authenticity_token")).attr("value")
	if token == "" {
		return nil, fmt.Errorf("%w: missing Gradescope login form or authenticity token", ErrUnexpectedPage)
	}

	fields := url.Values{
		"utf8":                     {"✓"},
		"session[email]":           {email},
		"session[password]":        {password},
		"session[remember_me]":     {"0"},
		"session[remember_me_sso]": {"0"},
		"commit":                   {"Log In"},
		"authenticity_token":       {token},
	}
	headers := http.Header{
		"Content-Type": {"application/x-www-form-urlencoded"},
		"Referer":      {home.url.String()},
	}
	login, err := state.request(ctx, http.MethodPost, "/login", strings.NewReader(fields.Encode()), headers)
	if err != nil {
		var httpErr *HTTPError
		if errors.Is(err, ErrNotAuthenticated) || (errors.As(err, &httpErr) &&
			(httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusUnprocessableEntity)) {
			return nil, ErrInvalidCredentials
		}
		return nil, err
	}
	if login.url.Path != "/account" {
		login, err = state.request(ctx, http.MethodGet, "/account", nil, nil)
		if errors.Is(err, ErrNotAuthenticated) {
			return nil, ErrInvalidCredentials
		}
		if err != nil {
			return nil, err
		}
	}
	page, err = login.document()
	if err != nil {
		return nil, err
	}
	if loginForm(page) != nil || login.url.Path == "/login" {
		return nil, ErrInvalidCredentials
	}
	if page.first(withAttribute("", "id", "account-show")) == nil {
		return nil, fmt.Errorf("%w: missing account dashboard after login", ErrUnexpectedPage)
	}
	return &Session{state: state}, nil
}

// Logout ends this session on Gradescope. It can be retried after a request failure.
func (s *Session) Logout(ctx context.Context) error {
	if s.state == nil {
		return nil
	}
	state := s.state
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.http == nil {
		return nil
	}
	_, err := state.request(ctx, http.MethodGet, "/logout", nil, nil)
	if err != nil && !errors.Is(err, ErrNotAuthenticated) {
		return err
	}
	state.http = nil
	return nil
}

type response struct {
	url  *url.URL
	body []byte
}

func (s *Session) request(ctx context.Context, method, path string, body io.Reader, headers http.Header) (response, error) {
	if s.state == nil {
		return response{}, ErrNotAuthenticated
	}
	s.state.mu.RLock()
	defer s.state.mu.RUnlock()
	if s.state.http == nil {
		return response{}, ErrNotAuthenticated
	}
	result, err := s.state.request(ctx, method, path, body, headers)
	if err == nil && result.url.Path == "/login" {
		return response{}, ErrNotAuthenticated
	}
	return result, err
}

func (s *sessionState) request(ctx context.Context, method, path string, body io.Reader, headers http.Header) (response, error) {
	target, err := s.origin.Parse(path)
	if err != nil || !sameOrigin(target, s.origin) {
		return response{}, errors.New("gradescope: invalid request URL")
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return response{}, err
	}
	for name, values := range headers {
		req.Header[name] = values
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return response{}, fmt.Errorf("gradescope: %s %s: %w", method, target.Path, err)
	}
	defer resp.Body.Close()

	const maxBody = 32 << 20
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return response{}, fmt.Errorf("gradescope: read response for %s: %w", target.Path, err)
	}
	if len(content) > maxBody {
		return response{}, fmt.Errorf("gradescope: response for %s exceeds %d bytes", target.Path, maxBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		httpErr := &HTTPError{Method: method, Path: target.Path, StatusCode: resp.StatusCode}
		switch {
		case resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusUnauthorized &&
			strings.Contains(string(content), "You are not authorized"):
			return response{}, errors.Join(ErrForbidden, httpErr)
		case resp.StatusCode == http.StatusUnauthorized:
			return response{}, errors.Join(ErrNotAuthenticated, httpErr)
		}
		return response{}, httpErr
	}
	return response{url: resp.Request.URL, body: content}, nil
}

func sameOrigin(a, b *url.URL) bool {
	return a != nil && a.User == nil && a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

var numericID = regexp.MustCompile(`^[0-9]+$`)

func coursePath(courseID string) (string, error) {
	if !numericID.MatchString(courseID) {
		return "", errors.New("gradescope: course ID must contain only digits")
	}
	return "/courses/" + courseID, nil
}

func assignmentPath(courseID, assignmentID string) (string, error) {
	path, err := coursePath(courseID)
	if err != nil {
		return "", err
	}
	if !numericID.MatchString(assignmentID) {
		return "", errors.New("gradescope: assignment ID must contain only digits")
	}
	return path + "/assignments/" + assignmentID, nil
}
