package gradescope_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/GaryDu0123/go-gradescope"
)

func TestStudentAssignmentsCoursePage(t *testing.T) {
	const course = "/courses/123"
	const populated = `<table id="assignments-student-table">
		<thead><tr><th>Name</th><th>Status</th></tr></thead>
		<tbody><tr><th><a href="/courses/123/assignments/456/submissions/789">Final Exam</a></th>
		<td>9 / 10</td></tr></tbody>
	</table>`
	tests := []struct {
		name             string
		assignmentsReply int
		coursePage       string
		wantID           string
		wantErr          error
	}{
		{"redirected to dashboard", http.StatusFound, populated, "456", nil},
		{"assignment route has no list", http.StatusOK, populated, "456", nil},
		{"assignment route not found", http.StatusNotFound, populated, "456", nil},
		{"empty table", http.StatusForbidden, `<table id="assignments-student-table"><tbody></tbody></table>`, "", nil},
		{"empty message", http.StatusForbidden, `<main><p>This course has no visible assignments.</p></main>`, "", nil},
		{"unknown course layout", http.StatusForbidden, `<main><h1>Course</h1></main>`, "", gradescope.ErrUnexpectedPage},
		{"expired session", http.StatusUnauthorized, "", "", gradescope.ErrNotAuthenticated},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mock := mockTransport(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					io.WriteString(w, `<form action="/login"><input name="authenticity_token" value="token"></form>`)
				case "/login":
					http.Redirect(w, r, "/account", http.StatusFound)
				case "/account":
					io.WriteString(w, `<div id="account-show">One course has no assignments.</div>`)
				case course + "/assignments":
					if test.assignmentsReply == http.StatusFound {
						http.Redirect(w, r, "/account", http.StatusFound)
						return
					}
					w.WriteHeader(test.assignmentsReply)
					io.WriteString(w, `<main><h1>Assignments</h1></main>`)
				case course:
					if test.assignmentsReply == http.StatusUnauthorized {
						t.Error("requested course page after the session expired")
					}
					io.WriteString(w, test.coursePage)
				default:
					http.NotFound(w, r)
				}
			})
			client, err := gradescope.NewClient(gradescope.Config{BaseURL: "https://gradescope.test", Transport: mock})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			session, err := client.Login(ctx, "student@example.test", "password")
			if err != nil {
				t.Fatal(err)
			}
			assignments, err := session.ListAssignments(ctx, "123")
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("ListAssignments error = %v, want %v", err, test.wantErr)
			}
			if test.wantID == "" {
				if len(assignments) != 0 {
					t.Fatalf("unexpected assignments: %+v", assignments)
				}
				return
			}
			if len(assignments) != 1 || assignments[0].ID != test.wantID ||
				assignments[0].Grade == nil || *assignments[0].Grade != 9 {
				t.Fatalf("unexpected assignments: %+v", assignments)
			}
		})
	}
}
