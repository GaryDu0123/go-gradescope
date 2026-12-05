package gradescope_test

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GaryDu0123/go-gradescope"
)

func TestInstructorAndSubmissionEndpoints(t *testing.T) {
	const course = "/courses/100"
	const assignment = course + "/assignments/500"
	const dueUTC = "2026-12-06T04:59:00Z"
	mock := mockTransport(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			fmt.Fprint(w, `<form action="/login"><input name="authenticity_token" value="login-token"></form>`)
		case r.URL.Path == "/login":
			http.SetCookie(w, &http.Cookie{Name: "_gradescope_session", Value: "staff", Path: "/"})
			http.Redirect(w, r, "/account", http.StatusFound)
		case r.URL.Path == "/account":
			fmt.Fprint(w, `<div id="account-show">
				<button class="js-createNewCourse">Create a course</button>
				<h2 class="pageHeading">Instructor Courses</h2>
				<div class="courseList"><div class="courseList--term">Fall 2026</div>
					<a href="/courses/100"><h3 class="courseBox--shortname">Course A</h3></a>
				</div>
				<h2 class="pageHeading">Student Courses</h2>
				<div class="courseList"><div class="courseList--term">Spring 2025</div>
					<a href="/courses/200"><h3 class="courseBox--shortname">Course B</h3></a>
				</div>
			</div>`)
		case r.URL.Path == course+"/assignments":
			fmt.Fprintf(w, `<div data-react-class="AssignmentsTable" data-react-props="%s"></div>`,
				html.EscapeString(`{"table_data":[{"type":"section","title":"Quizzes"},{"type":"assignment","title":"Go & Data","url":"`+assignment+`","submission_window":{"due_date":"`+dueUTC+`","release_date":null},"total_points":100}]}`))
		case r.URL.Path == course+"/memberships":
			fmt.Fprintf(w, `<table class="js-rosterTable">
				<thead><tr><th>Name</th><th>Email</th><th>Role</th><th>Submissions</th><th>Edit</th><th>Remove</th></tr></thead>
				<tbody><tr class="rosterRow"><td>
					<button class="rosterCell--editIcon" data-role="0" data-email="student@example.com" data-cm="%s"></button>
					<button class="js-rosterName" data-url="/courses/100/gradebook.json?user_id=77&amp;x=y"></button>
				</td><td>student@example.com</td><td>Student</td><td>3</td><td></td><td></td></tr></tbody>
			</table>`, html.EscapeString(`{"full_name":"Example Student","first_name":"Example","last_name":"Student","sid":"2001"}`))
		case r.URL.Path == assignment+"/extensions" && r.Method == http.MethodGet:
			fmt.Fprintf(w, `<meta name="csrf-token" content="extension-token">
				<table class="table js-overridesTable"><tbody><tr><td>
					<div data-react-class="EditExtension" data-react-props="%s"></div>
				</td></tr></tbody></table>`,
				html.EscapeString(`{"studentName":"Example Student","timezone":{"identifier":"America/New_York"},"override":{"user_id":77,"settings":{"due_date":{"value":"2026-12-05T23:59"}}}}`))
		case r.URL.Path == assignment+"/extensions" && r.Method == http.MethodPost:
			var body struct {
				Override struct {
					UserID   string `json:"user_id"`
					Settings struct {
						Due struct {
							Value string `json:"value"`
						} `json:"due_date"`
					} `json:"settings"`
				} `json:"override"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("extension JSON: %v", err)
			}
			if r.Header.Get("X-Csrf-Token") != "extension-token" || body.Override.UserID != "77" ||
				body.Override.Settings.Due.Value != dueUTC {
				t.Errorf("unexpected extension payload: %+v", body)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == assignment+"/edit":
			fmt.Fprint(w, `<input name="authenticity_token" value="edit-token">`)
		case r.URL.Path == assignment && r.Method == http.MethodPost:
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("assignment form: %v", err)
			}
			if r.FormValue("authenticity_token") != "edit-token" || r.FormValue("_method") != "patch" ||
				r.FormValue("assignment[due_date_string]") != "2026-12-05T23:59" ||
				r.FormValue("assignment[allow_late_submissions]") != "0" {
				t.Errorf("unexpected assignment form: %v", r.Form)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == course:
			fmt.Fprint(w, `<meta name="csrf-token" content="submission-token">`)
		case r.URL.Path == assignment+"/submissions" && r.Method == http.MethodPost:
			file, header, err := r.FormFile("submission[files][]")
			if err != nil {
				t.Errorf("submission form: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			body, err := io.ReadAll(file)
			if err != nil || string(body) != "example file" || header.Filename != "answer.txt" ||
				r.FormValue("authenticity_token") != "submission-token" || r.FormValue("submission[method]") != "upload" {
				t.Errorf("unexpected submission: name %q, content %q, error %v", header.Filename, body, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			http.Redirect(w, r, assignment+"/submissions/501", http.StatusFound)
		case r.URL.Path == assignment+"/submissions/501":
			fmt.Fprint(w, `<h1>Submission</h1>`)
		default:
			http.NotFound(w, r)
		}
	})
	client, err := gradescope.NewClient(gradescope.Config{BaseURL: "https://gradescope.test", Transport: mock})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	session, err := client.Login(ctx, "staff@example.com", "password")
	if err != nil {
		t.Fatal(err)
	}
	courses, err := session.ListCourses(ctx)
	if err != nil || len(courses.Instructor) != 1 || courses.Instructor[0].ID != "100" ||
		len(courses.Student) != 1 || courses.Student[0].ID != "200" {
		t.Fatalf("course roles: %+v, %v", courses, err)
	}
	assignments, err := session.ListAssignments(ctx, "100")
	if err != nil || len(assignments) != 1 || assignments[0].Title != "Go & Data" || assignments[0].ID != "500" ||
		assignments[0].Points == nil || *assignments[0].Points != 100 || assignments[0].ReleaseDate != nil ||
		assignments[0].DueDate == nil || assignments[0].DueDate.UTC().Format(time.RFC3339) != dueUTC {
		t.Fatalf("instructor assignments: %+v, %v", assignments, err)
	}
	members, err := session.ListCourseMembers(ctx, "100")
	if err != nil || len(members) != 1 || members[0].UserID != "77" || members[0].Role != "Student" ||
		members[0].SubmissionCount == nil || *members[0].SubmissionCount != 3 {
		t.Fatalf("course members: %+v, %v", members, err)
	}
	extensions, err := session.ListExtensions(ctx, "100", "500")
	if err != nil || len(extensions) != 1 || extensions[0].UserID != "77" ||
		extensions[0].DueDate == nil || extensions[0].DueDate.UTC().Format(time.RFC3339) != dueUTC {
		t.Fatalf("extension dates: %+v, %v", extensions, err)
	}
	if err := session.UpsertExtension(ctx, "100", "500", "77", extensions[0].AssignmentDates); err != nil {
		t.Fatal(err)
	}
	if err := session.UpdateAssignmentDates(ctx, "100", "500", extensions[0].AssignmentDates); err != nil {
		t.Fatal(err)
	}
	link, err := session.UploadSubmission(ctx, "100", "500", "", gradescope.SubmissionFile{
		Name: `C:\notes\answer.txt`, Reader: strings.NewReader("example file"),
	})
	if err != nil || link != "https://gradescope.test"+assignment+"/submissions/501" {
		t.Fatalf("submission URL: %q, %v", link, err)
	}
}
