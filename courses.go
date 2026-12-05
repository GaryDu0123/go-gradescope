package gradescope

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Course is a Gradescope course visible on the account dashboard.
type Course struct {
	ID              string
	Name            string
	FullName        string
	Term            string
	Semester        string
	Year            string
	AssignmentCount *int
	URL             string
}

// Courses groups the dashboard courses by the account's role.
type Courses struct {
	Student    []Course
	Instructor []Course
}

// ListCourses returns the courses on the account dashboard.
func (s *Session) ListCourses(ctx context.Context) (Courses, error) {
	var result Courses
	resp, err := s.request(ctx, http.MethodGet, "/account", nil, nil)
	if err != nil {
		return result, err
	}
	page, err := protectedDocument(resp)
	if err != nil {
		return result, err
	}
	dashboard := page.first(withAttribute("", "id", "account-show"))
	if dashboard == nil {
		return result, fmt.Errorf("%w: missing account dashboard", ErrUnexpectedPage)
	}
	isInstructor := page.first(withClass("js-createNewCourse")) != nil
	term := ""
	dashboard.walk(func(item *element) {
		switch {
		case item.tag == "h2" && item.hasClass("pageHeading"):
			switch strings.ToLower(item.text()) {
			case "student courses", "enrolled courses":
				isInstructor = false
			case "instructor courses", "staff courses":
				isInstructor = true
			}
		case item.hasClass("courseList--term"):
			term = item.text()
		case item.tag == "a":
			title := item.first(withClass("courseBox--shortname"))
			if title == nil {
				return
			}
			link, err := resp.url.Parse(item.attr("href"))
			if err != nil || !sameOrigin(link, resp.url) {
				return
			}
			id := idFromPath(link.Path, "courses")
			if id == "" {
				return
			}
			course := Course{
				ID: id, Name: title.text(), FullName: item.first(withClass("courseBox--name")).text(),
				Term: term, URL: link.String(),
			}
			if parts := strings.Fields(term); len(parts) > 1 {
				course.Semester = strings.Join(parts[:len(parts)-1], " ")
				course.Year = parts[len(parts)-1]
			}
			if count := strings.Fields(item.first(withClass("courseBox--assignments")).text()); len(count) > 0 {
				if n, err := strconv.Atoi(count[0]); err == nil {
					course.AssignmentCount = &n
				}
			}
			if isInstructor {
				result.Instructor = append(result.Instructor, course)
			} else {
				result.Student = append(result.Student, course)
			}
		}
	})
	return result, nil
}

// Member describes a user on a course roster.
type Member struct {
	CourseID        string
	UserID          string
	FullName        string
	FirstName       string
	LastName        string
	SID             string
	Email           string
	Role            string
	Sections        string
	SubmissionCount *int
}

// ListCourseMembers reads a course roster with the account's current permissions.
func (s *Session) ListCourseMembers(ctx context.Context, courseID string) ([]Member, error) {
	path, err := coursePath(courseID)
	if err != nil {
		return nil, err
	}
	resp, err := s.request(ctx, http.MethodGet, path+"/memberships", nil, nil)
	if err != nil {
		return nil, err
	}
	page, err := protectedDocument(resp)
	if err != nil {
		return nil, err
	}
	table := page.first(withClass("js-rosterTable"))
	if table == nil {
		return nil, fmt.Errorf("%w: missing roster table", ErrUnexpectedPage)
	}
	headers := table.first(withTag("thead"))
	submissionColumn := -1
	if headers != nil {
		for i, header := range headers.descendants(withTag("th")) {
			if strings.Contains(strings.ToLower(header.text()), "submission") {
				submissionColumn = i
				break
			}
		}
		if n := len(headers.descendants(withTag("th"))); submissionColumn < 0 && n >= 6 {
			submissionColumn = n - 3
		}
	}
	roles := map[string]string{"0": "Student", "1": "Instructor", "2": "TA", "3": "Reader"}
	members := []Member{}
	for _, row := range table.descendants(withClass("rosterRow")) {
		edit := row.first(withClass("rosterCell--editIcon"))
		var person struct {
			FullName  string `json:"full_name"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
			SID       string `json:"sid"`
		}
		if err := json.Unmarshal([]byte(edit.attr("data-cm")), &person); err != nil {
			return nil, fmt.Errorf("%w: invalid roster member data: %v", ErrUnexpectedPage, err)
		}
		role := edit.attr("data-role")
		if label := roles[role]; label != "" {
			role = label
		}
		member := Member{
			CourseID: courseID, FullName: person.FullName, FirstName: person.FirstName,
			LastName: person.LastName, SID: person.SID, Email: edit.attr("data-email"),
			Sections: edit.attr("data-sections"), Role: role,
		}
		if link, err := url.Parse(row.first(withClass("js-rosterName")).attr("data-url")); err == nil {
			member.UserID = link.Query().Get("user_id")
		}
		cells := row.descendants(withTag("td"))
		if submissionColumn >= 0 && submissionColumn < len(cells) {
			if count, err := strconv.Atoi(cells[submissionColumn].text()); err == nil {
				member.SubmissionCount = &count
			}
		}
		members = append(members, member)
	}
	return members, nil
}

func idFromPath(path, resource string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for index, part := range parts {
		if part == resource && index+1 < len(parts) && numericID.MatchString(parts[index+1]) {
			return parts[index+1]
		}
	}
	return ""
}
