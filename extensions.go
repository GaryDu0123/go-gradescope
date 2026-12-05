package gradescope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"
)

// Extension is a student's overridden submission window.
type Extension struct {
	UserID string
	Name   string
	AssignmentDates
}

// ListExtensions reads the current extensions for an assignment.
func (s *Session) ListExtensions(ctx context.Context, courseID, assignmentID string) ([]Extension, error) {
	path, err := assignmentPath(courseID, assignmentID)
	if err != nil {
		return nil, err
	}
	resp, err := s.request(ctx, http.MethodGet, path+"/extensions", nil, nil)
	if err != nil {
		return nil, err
	}
	page, err := protectedDocument(resp)
	if err != nil {
		return nil, err
	}
	table := page.first(withClass("js-overridesTable"))
	if table == nil {
		return nil, fmt.Errorf("%w: missing extensions table", ErrUnexpectedPage)
	}
	result := []Extension{}
	for _, editor := range table.descendants(withAttribute("", "data-react-class", "EditExtension")) {
		var data struct {
			Name     string `json:"studentName"`
			Timezone struct {
				Identifier string `json:"identifier"`
			} `json:"timezone"`
			Override struct {
				UserID   json.RawMessage `json:"user_id"`
				Settings map[string]struct {
					Value string `json:"value"`
				} `json:"settings"`
			} `json:"override"`
		}
		if err := json.Unmarshal([]byte(editor.attr("data-react-props")), &data); err != nil {
			return nil, fmt.Errorf("%w: invalid extension data: %v", ErrUnexpectedPage, err)
		}
		userID := strings.Trim(string(data.Override.UserID), `"`)
		if !numericID.MatchString(userID) {
			return nil, fmt.Errorf("%w: missing extension user ID", ErrUnexpectedPage)
		}
		loc := time.UTC
		if data.Timezone.Identifier != "" {
			loc, err = time.LoadLocation(data.Timezone.Identifier)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid extension timezone: %v", ErrUnexpectedPage, err)
			}
		}
		settings := data.Override.Settings
		dates, err := (assignmentDatesText{
			Release: settings["release_date"].Value,
			Due:     settings["due_date"].Value,
			Late:    settings["hard_due_date"].Value,
		}).parse(loc)
		if err != nil {
			return nil, err
		}
		result = append(result, Extension{UserID: userID, Name: data.Name, AssignmentDates: dates})
	}
	return result, nil
}

// UpsertExtension creates or updates an assignment extension. Only supplied
// dates are sent. At least one date is required.
func (s *Session) UpsertExtension(ctx context.Context, courseID, assignmentID, userID string, dates AssignmentDates) error {
	path, err := assignmentPath(courseID, assignmentID)
	if err != nil {
		return err
	}
	if !numericID.MatchString(userID) {
		return errors.New("gradescope: user ID must contain only digits")
	}
	if dates.ReleaseDate == nil && dates.DueDate == nil && dates.LateDueDate == nil {
		return errors.New("gradescope: provide at least one extension date")
	}
	if err := validateDateOrder(dates); err != nil {
		return err
	}
	settings := map[string]any{"visible": true}
	for label, date := range map[string]*time.Time{
		"release_date": dates.ReleaseDate, "due_date": dates.DueDate, "hard_due_date": dates.LateDueDate,
	} {
		if date != nil {
			settings[label] = map[string]string{"type": "absolute", "value": date.UTC().Format(time.RFC3339)}
		}
	}
	body, err := json.Marshal(map[string]any{"override": map[string]any{
		"user_id": userID, "settings": settings,
	}})
	if err != nil {
		return err
	}
	path += "/extensions"
	resp, page, err := s.fetchDocument(ctx, path)
	if err != nil {
		return err
	}
	token, err := metaCSRF(page)
	if err != nil {
		return err
	}
	headers := http.Header{
		"Content-Type": {"application/json"},
		"Accept":       {"application/json"},
		"Referer":      {resp.url.String()},
		"X-Csrf-Token": {token},
	}
	_, err = s.request(ctx, http.MethodPost, path, bytes.NewReader(body), headers)
	return err
}

func validateDateOrder(dates AssignmentDates) error {
	var previous *time.Time
	for _, date := range []*time.Time{dates.ReleaseDate, dates.DueDate, dates.LateDueDate} {
		if date == nil {
			continue
		}
		if previous != nil && previous.After(*date) {
			return errors.New("gradescope: dates must be ordered release, due, then late due")
		}
		previous = date
	}
	return nil
}
