package gradescope

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// SessionState contains authentication secrets and must be stored encrypted.
type SessionState struct {
	Origin  string
	Cookies []SessionCookie
}

type SessionCookie struct {
	URL    string
	Cookie http.Cookie
}

type cookieKey struct{ domain, path, name string }
type recordingJar struct {
	mu      sync.Mutex
	jar     *cookiejar.Jar
	records map[cookieKey]SessionCookie
}

func (j *recordingJar) Cookies(u *url.URL) []*http.Cookie { return j.jar.Cookies(u) }

func (j *recordingJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	j.jar.SetCookies(u, cookies)
	for _, incoming := range cookies {
		cookie := *incoming
		domain := strings.ToLower(strings.TrimPrefix(cookie.Domain, "."))
		host := strings.ToLower(u.Hostname())
		if domain == "" {
			domain = host
		} else if domain != host && !strings.HasSuffix(host, "."+domain) {
			continue
		}
		if !strings.HasPrefix(cookie.Path, "/") {
			cookie.Path = "/"
			if i := strings.LastIndex(u.Path, "/"); i > 0 {
				cookie.Path = u.Path[:i]
			}
		}
		key := cookieKey{domain, cookie.Path, cookie.Name}
		if cookie.MaxAge < 0 || (cookie.MaxAge == 0 && !cookie.Expires.IsZero() && !cookie.Expires.After(now)) {
			delete(j.records, key)
			continue
		}
		if cookie.MaxAge > 0 {
			cookie.Expires = now.Add(time.Duration(min(cookie.MaxAge, 365*24*3600)) * time.Second)
			cookie.MaxAge = 0
		}
		cookie.Raw, cookie.RawExpires, cookie.Unparsed = "", "", nil
		j.records[key] = SessionCookie{URL: (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String(), Cookie: cookie}
	}
}

func (c *Client) newSession(saved *SessionState) (*sessionState, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	recording := &recordingJar{jar: jar, records: make(map[cookieKey]SessionCookie)}
	if saved != nil {
		if saved.Origin != c.origin.String() || len(saved.Cookies) > 128 {
			return nil, ErrNotAuthenticated
		}
		for _, record := range saved.Cookies {
			u, err := url.Parse(record.URL)
			if err != nil || !sameOrigin(u, c.origin) || u.User != nil {
				return nil, ErrNotAuthenticated
			}
			recording.SetCookies(u, []*http.Cookie{&record.Cookie})
		}
	}
	return &sessionState{origin: c.origin, http: &http.Client{
		Jar: recording, Timeout: c.timeout, Transport: c.transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !sameOrigin(req.URL, c.origin) || len(via) >= 10 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}}, nil
}

// Export snapshots the session without making a network request.
func (s *Session) Export() (*SessionState, error) {
	if s.state == nil {
		return nil, ErrNotAuthenticated
	}
	s.state.mu.RLock()
	defer s.state.mu.RUnlock()
	if s.state.http == nil {
		return nil, ErrNotAuthenticated
	}
	jar := s.state.http.Jar.(*recordingJar)
	jar.mu.Lock()
	defer jar.mu.Unlock()
	state := &SessionState{Origin: s.state.origin.String()}
	for _, record := range jar.records {
		if record.Cookie.Expires.IsZero() || record.Cookie.Expires.After(time.Now()) {
			state.Cookies = append(state.Cookies, record)
		}
	}
	if len(state.Cookies) == 0 {
		return nil, ErrNotAuthenticated
	}
	return state, nil
}

// RestoreSession rebuilds the cookie jar for the same configured origin.
func (c *Client) RestoreSession(saved *SessionState) (*Session, error) {
	if saved == nil || len(saved.Cookies) == 0 {
		return nil, ErrNotAuthenticated
	}
	state, err := c.newSession(saved)
	if err != nil {
		return nil, err
	}
	return &Session{state: state}, nil
}
