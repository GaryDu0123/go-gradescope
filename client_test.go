package gradescope_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GaryDu0123/go-gradescope"
)

func TestConcurrentAccounts(t *testing.T) {
	const count = 12
	var serial atomic.Int64
	var arrivals atomic.Int32
	loginsReady := make(chan struct{})
	mock := mockTransport(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			token := fmt.Sprint(serial.Add(1))
			http.SetCookie(w, &http.Cookie{Name: "_gradescope_session", Value: token, Path: "/"})
			fmt.Fprintf(w, `<!doctype html><html><head><script>if (a < b) { console.log("</form>") }</script></head>
				<body><form action="/login"><input type=hidden name=authenticity_token value="%s">
				<input required name="session[email]"></form></body></html>`, token)
		case "/login":
			cookie, err := r.Cookie("_gradescope_session")
			id := r.PostFormValue("session[email]")
			if r.Method != http.MethodPost || err != nil || cookie.Value != r.PostFormValue("authenticity_token") ||
				r.URL.RawQuery != "" || r.PostFormValue("session[password]") != "p&ss=word" || id == "" {
				http.Error(w, "invalid form or session cookie", http.StatusUnauthorized)
				return
			}
			if arrivals.Add(1) == count {
				close(loginsReady)
			}
			select {
			case <-loginsReady:
			case <-r.Context().Done():
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "_gradescope_session", Value: id, Path: "/"})
			http.Redirect(w, r, "/account", http.StatusFound)
		case "/account":
			cookie, err := r.Cookie("_gradescope_session")
			if err != nil || !strings.HasPrefix(cookie.Value, "10") {
				http.Error(w, "sign in required", http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `<div id=account-show>
			  <h2 class=pageHeading>Student Courses</h2>
			  <div class=courseList><div class=courseList--term>Fall 2026</div>
			  <a href="/courses/%s"><h3 class=courseBox--shortname>Course %s</h3>
			   <div class=courseBox--name>Systems &amp; Data</div>
			   <div class=courseBox--assignments>1 assignment</div></a></div>
			</div>`, cookie.Value, cookie.Value)
		case "/logout":
			http.SetCookie(w, &http.Cookie{Name: "_gradescope_session", Path: "/", MaxAge: -1})
			w.WriteHeader(http.StatusNoContent)
		default:
			cookie, err := r.Cookie("_gradescope_session")
			if err != nil || !strings.HasPrefix(r.URL.Path, "/courses/"+cookie.Value) {
				http.Error(w, "wrong account", http.StatusForbidden)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/assignments") {
				w.WriteHeader(http.StatusUnauthorized)
				io.WriteString(w, `{"error":"You are not authorized to access this page."}`)
				return
			}
			fmt.Fprintf(w, `<table id=assignments-student-table>
			  <tr role=row><th>Name</th><th>Status</th><th>Released</th></tr>
			  <tr role=row><th><a href="%s/assignments/20/submissions/9">Quiz &amp; review</a></th><td>9 / 10</td>
				<td><time class=submissionTimeChart--releaseDate datetime="2026-12-01T10:00:00-05:00"></time>
				    <time class=submissionTimeChart--dueDate datetime="2026-12-02T10:00:00-05:00"></time>
				    <time class=submissionTimeChart--dueDate datetime="2026-12-03T10:00:00-05:00"></time></td></tr>
			  <tr role=row><th><button class=js-submitAssignment data-assignment-id=21>Homework</button></th><td>Submitted</td></tr>
			  <tr role=row><th>Past quiz</th><td>Missing</td></tr>
			</table><table><tr role=row class=dropzonePreview--fileNameHeader><th>Filename</th><td>file.pdf</td></tr></table>`, r.URL.Path)
		}
	})
	client, err := gradescope.NewClient(gradescope.Config{BaseURL: "https://gradescope.test", Transport: mock})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sessions := make([]*gradescope.Session, count)
	var wg sync.WaitGroup
	for i := range sessions {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprint(1000 + i)
			session, err := client.Login(ctx, id, "p&ss=word")
			if err != nil {
				t.Errorf("login %s: %v", id, err)
				return
			}
			sessions[i] = session
			courses, err := session.ListCourses(ctx)
			if err != nil || len(courses.Student) != 1 {
				t.Errorf("courses %s: %+v, %v", id, courses, err)
				return
			}
			course := courses.Student[0]
			if course.ID != id || course.FullName != "Systems & Data" || course.Year != "2026" ||
				course.AssignmentCount == nil || *course.AssignmentCount != 1 {
				t.Errorf("wrong account or dashboard data: %+v", course)
			}
			items, err := session.ListAssignments(ctx, id)
			if err != nil || len(items) != 3 {
				t.Errorf("assignments %s: %+v, %v", id, items, err)
				return
			}
			first := items[0]
			if first.ID != "20" || first.Title != "Quiz & review" || first.Grade == nil || *first.Grade != 9 ||
				first.Points == nil || *first.Points != 10 || first.Status != "Submitted" ||
				first.ReleaseDate == nil || first.DueDate == nil || first.DueDate.UTC().Hour() != 15 ||
				first.LateDueDate == nil || items[1].ID != "21" || items[2].ID != "" || items[2].DueDate != nil {
				t.Errorf("unexpected student assignments: %+v", items)
			}
		}(i)
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	if err := sessions[0].Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions[0].ListCourses(ctx); !errors.Is(err, gradescope.ErrNotAuthenticated) {
		t.Fatalf("logged-out session returned %v", err)
	}
	for i, session := range sessions[1:] {
		courses, err := session.ListCourses(ctx)
		if err != nil || len(courses.Student) != 1 || courses.Student[0].ID != fmt.Sprint(1001+i) {
			t.Fatalf("logging out one account affected another: %+v, %v", courses, err)
		}
	}
}

func TestFailedLoginAndRedirect(t *testing.T) {
	var otherSiteRequests atomic.Int32
	loginPage := `<form action="/login"><input name=authenticity_token value="token"></form>`
	mock := mockTransport(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Host == "other.test":
			otherSiteRequests.Add(1)
		case r.Method == http.MethodPost && r.PostFormValue("session[email]") == "redirect":
			http.Redirect(w, r, "https://other.test", http.StatusTemporaryRedirect)
		case r.URL.Path == "/account":
			http.Redirect(w, r, "/login", http.StatusFound)
		default:
			io.WriteString(w, loginPage)
		}
	})
	client, err := gradescope.NewClient(gradescope.Config{BaseURL: "https://gradescope.test", Transport: mock})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if session, err := client.Login(ctx, "bad", "password"); session != nil || !errors.Is(err, gradescope.ErrInvalidCredentials) {
		t.Fatalf("bad credentials: session=%v err=%v", session, err)
	}
	if session, err := client.Login(ctx, "redirect", "password"); session != nil || err == nil || otherSiteRequests.Load() != 0 {
		t.Fatalf("cross-origin redirect: session=%v err=%v requests=%d", session, err, otherSiteRequests.Load())
	}
}

// mockTransport exercises net/http cookies and redirects without opening sockets.
type mockTransport http.HandlerFunc

func (f mockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	recorder := httptest.NewRecorder()
	f(recorder, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	resp := recorder.Result()
	resp.Request = r
	return resp, nil
}
