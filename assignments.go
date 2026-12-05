package gradescope

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// AssignmentDates contains the submission window. A nil field denotes an unset date.
type AssignmentDates struct {
	ReleaseDate *time.Time `json:"release_date"`
	DueDate     *time.Time `json:"due_date"`
	LateDueDate *time.Time `json:"late_due_date"`
}

// Assignment represents a row on the student or instructor assignment page.
// Gradescope may omit the ID and URL on student rows without a link or button.
type Assignment struct {
	ID     string
	Title  string
	URL    string
	Status string
	Grade  *float64
	Points *float64
	AssignmentDates
}

var errMissingStudentAssignmentTable = fmt.Errorf("%w: missing student assignment table", ErrUnexpectedPage)

// ListAssignments returns the assignments visible to the authenticated account.
func (s *Session) ListAssignments(ctx context.Context, courseID string) ([]Assignment, error) {
	path, err := coursePath(courseID)
	if err != nil {
		return nil, err
	}
	resp, err := s.request(ctx, http.MethodGet, path+"/assignments", nil, nil)
	if err == nil {
		switch strings.TrimRight(resp.url.Path, "/") {
		case path:
			return parseAssignments(resp)
		case path + "/assignments":
			assignments, parseErr := parseAssignments(resp)
			if !errors.Is(parseErr, errMissingStudentAssignmentTable) {
				return assignments, parseErr
			}
		}
	} else if !errors.Is(err, ErrForbidden) {
		var httpErr *HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
			return nil, err
		}
	}

	// The student view is on the course page. The instructor route can
	// return an error or redirect to another page that has no assignment list.
	resp, err = s.request(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return nil, err
	}
	if actualPath := strings.TrimRight(resp.url.Path, "/"); actualPath != path && actualPath != path+"/assignments" {
		return nil, fmt.Errorf("%w: course page %s redirected to %s", ErrUnexpectedPage, path, actualPath)
	}
	return parseAssignments(resp)
}

func parseAssignments(resp response) ([]Assignment, error) {
	page, err := protectedDocument(resp)
	if err != nil {
		return nil, err
	}
	table := page.first(withAttribute("", "data-react-class", "AssignmentsTable"))
	if table != nil {
		return instructorAssignments(resp.url, table)
	}
	return studentAssignments(resp.url, page)
}

type assignmentDatesText struct {
	Release string `json:"release_date"`
	Due     string `json:"due_date"`
	Late    string `json:"hard_due_date"`
}

func instructorAssignments(pageURL *url.URL, table *element) ([]Assignment, error) {
	var data struct {
		Rows *[]struct {
			Type   string              `json:"type"`
			Title  string              `json:"title"`
			URL    string              `json:"url"`
			Window assignmentDatesText `json:"submission_window"`
			Points json.RawMessage     `json:"total_points"`
		} `json:"table_data"`
	}
	if err := json.Unmarshal([]byte(table.attr("data-react-props")), &data); err != nil {
		return nil, fmt.Errorf("%w: invalid instructor assignment data: %v", ErrUnexpectedPage, err)
	}
	if data.Rows == nil {
		return nil, fmt.Errorf("%w: missing instructor assignment rows", ErrUnexpectedPage)
	}
	result := []Assignment{}
	for _, row := range *data.Rows {
		if row.Type != "assignment" {
			continue
		}
		id, link := assignmentLink(pageURL, row.URL)
		if id == "" {
			return nil, fmt.Errorf("%w: missing instructor assignment ID", ErrUnexpectedPage)
		}
		dates, err := row.Window.parse(time.UTC)
		if err != nil {
			return nil, err
		}
		result = append(result, Assignment{
			ID: id, Title: row.Title, URL: link,
			Points: parseNumber(strings.Trim(string(row.Points), `"`)), AssignmentDates: dates,
		})
	}
	return result, nil
}

func studentAssignments(pageURL *url.URL, page *element) ([]Assignment, error) {
	result := []Assignment{}
	foundTable := false
	for _, table := range page.descendants(withTag("table")) {
		rows := table.descendants(withTag("tr"))
		if !isStudentAssignmentTable(pageURL, table, rows) {
			continue
		}
		foundTable = true
		for _, row := range rows {
			cells := rowCells(row)
			if len(cells) < 2 || row.hasClass("dropzonePreview--fileNameHeader") ||
				(cells[0].tag == "th" && cells[1].tag == "th") || cells[0].text() == "" {
				continue
			}
			item := Assignment{Title: cells[0].text(), Status: cells[1].text()}
			for _, anchor := range cells[0].descendants(withTag("a")) {
				item.ID, item.URL = assignmentLink(pageURL, anchor.attr("href"))
				if item.ID != "" {
					break
				}
			}
			if item.ID == "" {
				id := cells[0].first(withClass("js-submitAssignment")).attr("data-assignment-id")
				if numericID.MatchString(id) {
					item.ID = id
					courseID := idFromPath(pageURL.Path, "courses")
					path, err := assignmentPath(courseID, id)
					if err == nil {
						item.URL = pageURL.ResolveReference(&url.URL{Path: path}).String()
					}
				}
			}
			if grade, maxPoints, ok := strings.Cut(item.Status, "/"); ok {
				if points, total := parseNumber(grade), parseNumber(maxPoints); points != nil && total != nil {
					item.Grade, item.Points, item.Status = points, total, "Submitted"
				}
			}
			if len(cells) > 2 {
				times := cells[2]
				raw := assignmentDatesText{Release: times.first(withClass("submissionTimeChart--releaseDate")).attr("datetime")}
				due := times.descendants(withClass("submissionTimeChart--dueDate"))
				if len(due) > 0 {
					raw.Due = due[0].attr("datetime")
				}
				if len(due) > 1 {
					raw.Late = due[1].attr("datetime")
				}
				if late := times.first(withClass("submissionTimeChart--lateDueDate")).attr("datetime"); late != "" {
					raw.Late = late
				}
				dates, err := raw.parse(time.UTC)
				if err != nil {
					return nil, err
				}
				item.AssignmentDates = dates
			}
			result = append(result, item)
		}
	}
	if !foundTable {
		text := strings.ToLower(page.text())
		if !strings.Contains(text, "no assignments") && !strings.Contains(text, "no visible assignments") &&
			!strings.Contains(text, "there aren't any assignments") && !strings.Contains(text, "doesn't have any assignments") {
			return nil, errMissingStudentAssignmentTable
		}
	}
	return result, nil
}

func isStudentAssignmentTable(pageURL *url.URL, table *element, rows []*element) bool {
	if table.attr("id") == "assignments-student-table" {
		return true
	}
	if len(rows) == 0 {
		return false
	}
	if table.first(withClass("submissionTimeChart--dueDate")) != nil ||
		table.first(withClass("submissionTimeChart--releaseDate")) != nil ||
		table.first(withClass("js-submitAssignment")) != nil ||
		strings.Contains(strings.ToLower(rows[0].text()), "status") {
		return true
	}
	return table.first(func(item *element) bool {
		if item.tag != "a" {
			return false
		}
		id, _ := assignmentLink(pageURL, item.attr("href"))
		return id != ""
	}) != nil
}

func rowCells(row *element) []*element {
	var cells []*element
	for _, child := range row.children {
		if child.tag == "th" || child.tag == "td" {
			cells = append(cells, child)
		}
	}
	return cells
}

func assignmentLink(pageURL *url.URL, href string) (id, link string) {
	target, err := pageURL.Parse(href)
	if href == "" || err != nil || !sameOrigin(target, pageURL) {
		return "", ""
	}
	id = idFromPath(target.Path, "assignments")
	if id == "" {
		return "", ""
	}
	return id, target.String()
}

func parseNumber(value string) *float64 {
	point, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return nil
	}
	return &point
}

func (d assignmentDatesText) parse(location *time.Location) (AssignmentDates, error) {
	var dates AssignmentDates
	for _, field := range []struct {
		raw string
		dst **time.Time
	}{
		{d.Release, &dates.ReleaseDate},
		{d.Due, &dates.DueDate},
		{d.Late, &dates.LateDueDate},
	} {
		value, err := parseDate(field.raw, location)
		if err != nil {
			return AssignmentDates{}, err
		}
		*field.dst = value
	}
	return dates, nil
}

func parseDate(value string, location *time.Location) (*time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	for _, layout := range []string{
		time.RFC3339Nano, "2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05 -0700", "2006-01-02 15:04:05 -07:00",
		"2006-01-02 15:04:05 MST", "2006-01-02T15:04:05",
		"2006-01-02 15:04:05", "2006-01-02T15:04", time.DateOnly,
	} {
		if parsed, err := time.ParseInLocation(layout, value, location); err == nil {
			return &parsed, nil
		}
	}
	return nil, fmt.Errorf("%w: unrecognized assignment date %q", ErrUnexpectedPage, value)
}
