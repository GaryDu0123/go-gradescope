package gradescope

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"strings"
	"time"
)

const formDateLayout = "2006-01-02T15:04"

// UpdateAssignmentDates sets the full submission window. Nil dates are cleared.
// Convert supplied times to the course's timezone before calling this method.
func (s *Session) UpdateAssignmentDates(ctx context.Context, courseID, assignmentID string, dates AssignmentDates) error {
	if err := validateDateOrder(dates); err != nil {
		return err
	}
	allowLate := "0"
	if dates.LateDueDate != nil {
		allowLate = "1"
	}
	return s.updateAssignment(ctx, courseID, assignmentID, "/edit", map[string]string{
		"assignment[release_date_string]":    formDate(dates.ReleaseDate),
		"assignment[due_date_string]":        formDate(dates.DueDate),
		"assignment[allow_late_submissions]": allowLate,
		"assignment[hard_due_date_string]":   formDate(dates.LateDueDate),
	})
}

// UpdateAssignmentTitle changes an assignment's title.
func (s *Session) UpdateAssignmentTitle(ctx context.Context, courseID, assignmentID, title string) error {
	if strings.TrimSpace(title) == "" {
		return errors.New("gradescope: assignment title is required")
	}
	return s.updateAssignment(ctx, courseID, assignmentID, "/edit", map[string]string{
		"assignment[title]": title,
	})
}

// UpdateAutograderImage sets the image name for a programming assignment.
func (s *Session) UpdateAutograderImage(ctx context.Context, courseID, assignmentID, image string) error {
	if strings.TrimSpace(image) == "" {
		return errors.New("gradescope: image name is required")
	}
	return s.updateAssignment(ctx, courseID, assignmentID, "/configure_autograder", map[string]string{
		"source_page":            "configure_autograder",
		"assignment[image_name]": image,
	})
}

func (s *Session) updateAssignment(ctx context.Context, courseID, assignmentID, editSuffix string, fields map[string]string) error {
	assignment, err := assignmentPath(courseID, assignmentID)
	if err != nil {
		return err
	}
	edit, page, err := s.fetchDocument(ctx, assignment+editSuffix)
	if err != nil {
		return err
	}
	token := page.first(withAttribute("input", "name", "authenticity_token")).attr("value")
	if token == "" {
		return fmt.Errorf("%w: missing assignment edit token", ErrUnexpectedPage)
	}
	fields["utf8"], fields["_method"], fields["commit"], fields["authenticity_token"] = "✓", "patch", "Save", token
	updated, err := s.postMultipart(ctx, assignment, edit.url.String(), fields, nil)
	if err != nil {
		return err
	}
	if len(updated.body) == 0 {
		return nil
	}
	result, err := protectedDocument(updated)
	if err != nil {
		return err
	}
	if result.first(func(item *element) bool { return item.hasClass("error") && item.hasClass("form--requiredFieldStar") }) != nil ||
		strings.Contains(result.text(), "Docker image not found in your current course!") {
		return errors.New("gradescope: assignment changes were rejected")
	}
	return nil
}

// SubmissionFile describes one uploaded file. The caller owns Reader.
type SubmissionFile struct {
	Name   string
	Reader io.Reader
}

// UploadSubmission sends local files to an assignment that accepts file uploads.
// It returns the URL of the resulting submission.
func (s *Session) UploadSubmission(ctx context.Context, courseID, assignmentID, leaderboardName string, files ...SubmissionFile) (string, error) {
	assignment, err := assignmentPath(courseID, assignmentID)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", errors.New("gradescope: at least one submission file is required")
	}
	for _, file := range files {
		if file.Reader == nil || strings.TrimSpace(file.Name) == "" {
			return "", errors.New("gradescope: each submission file needs a name and reader")
		}
	}
	course, _ := coursePath(courseID)
	resp, page, err := s.fetchDocument(ctx, course)
	if err != nil {
		return "", err
	}
	token, err := metaCSRF(page)
	if err != nil {
		return "", err
	}
	fields := map[string]string{"utf8": "✓", "authenticity_token": token, "submission[method]": "upload"}
	if leaderboardName != "" {
		fields["submission[leaderboard_name]"] = leaderboardName
	}
	target := assignment + "/submissions"
	submission, err := s.postMultipart(ctx, target, resp.url.String(), fields, files)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(submission.url.Path, target+"/") || idFromPath(submission.url.Path, "submissions") == "" {
		return "", errors.New("gradescope: upload did not return a submission link")
	}
	return submission.url.String(), nil
}

func (s *Session) postMultipart(ctx context.Context, target, referer string, fields map[string]string, files []SubmissionFile) (response, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			return response{}, err
		}
	}
	for _, file := range files {
		name := path.Base(strings.ReplaceAll(file.Name, "\\", "/"))
		if name == "." || name == ".." || name == "/" || strings.ContainsAny(name, "\r\n\x00") {
			return response{}, errors.New("gradescope: invalid submission file name")
		}
		part, err := writer.CreateFormFile("submission[files][]", name)
		if err != nil {
			return response{}, err
		}
		if _, err := io.Copy(part, file.Reader); err != nil {
			return response{}, fmt.Errorf("gradescope: read submission file: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return response{}, err
	}
	headers := http.Header{"Content-Type": {writer.FormDataContentType()}, "Referer": {referer}}
	return s.request(ctx, http.MethodPost, target, &body, headers)
}

func (s *Session) fetchDocument(ctx context.Context, path string) (response, *element, error) {
	resp, err := s.request(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return response{}, nil, err
	}
	page, err := protectedDocument(resp)
	return resp, page, err
}

func metaCSRF(page *element) (string, error) {
	token := page.first(withAttribute("meta", "name", "csrf-token")).attr("content")
	if token == "" {
		return "", fmt.Errorf("%w: missing CSRF token", ErrUnexpectedPage)
	}
	return token, nil
}

func formDate(date *time.Time) string {
	if date == nil {
		return ""
	}
	return date.Format(formDateLayout)
}
