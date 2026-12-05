# go-gradescope

English · [简体中文](README.zh-CN.md)

An unofficial Gradescope SDK for Go 1.22+. This project is adapted from the Python repository [nyuoss/gradescope-api](https://github.com/nyuoss/gradescope-api) at commit [586ad51](https://github.com/nyuoss/gradescope-api/commit/586ad51). It uses the Go standard library and communicates directly with the Gradescope web application.

## Installation

Once the repository is published at its module path:

```sh
go get github.com/GaryDu0123/go-gradescope
```

For local development with `course-sync` or another consumer, run these commands in the consumer's module directory. The example assumes both repositories are in the same parent directory.

```sh
go mod edit -replace github.com/GaryDu0123/go-gradescope=../go-gradescope
go get github.com/GaryDu0123/go-gradescope
```

## Multiple accounts

Share a single `Client` and call `Login` once for each account. Login calls may run concurrently. Each successful login returns its own `Session`, which keeps its cookies in memory and can serve concurrent requests. Reuse that session for subsequent sync jobs. In a service, associate sessions with the service's own connection IDs.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/GaryDu0123/go-gradescope"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	client, err := gradescope.NewClient(gradescope.Config{})
	if err != nil {
		log.Fatal(err)
	}

	accounts := []struct{ email, password string }{
		{os.Getenv("GRADESCOPE_EMAIL_1"), os.Getenv("GRADESCOPE_PASSWORD_1")},
		{os.Getenv("GRADESCOPE_EMAIL_2"), os.Getenv("GRADESCOPE_PASSWORD_2")},
	}
	var jobs sync.WaitGroup
	for index, account := range accounts {
		jobs.Add(1)
		go func(index int, email, password string) {
			defer jobs.Done()
			session, err := client.Login(ctx, email, password)
			if err != nil {
				log.Printf("account %d login: %v", index+1, err)
				return
			}
			defer func() {
				logoutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := session.Logout(logoutCtx); err != nil {
					log.Printf("account %d logout: %v", index+1, err)
				}
			}()
			courses, err := session.ListCourses(ctx)
			if err != nil {
				log.Printf("account %d courses: %v", index+1, err)
				return
			}
			for _, course := range courses.Student {
				assignments, err := session.ListAssignments(ctx, course.ID)
				if err != nil {
					log.Printf("course %s assignments: %v", course.ID, err)
					continue
				}
				fmt.Printf("account %d | %s | %d assignments\n", index+1, course.Name, len(assignments))
			}
		}(index, account.email, account.password)
	}
	jobs.Wait()
}
```

## API

| Method | Behavior |
| --- | --- |
| `Client.Login` | Creates a session using a Gradescope email and password |
| `Session.ListCourses` | Lists student and instructor courses on the account dashboard |
| `Session.ListAssignments` | Reads the instructor or student assignment view, including available dates and grades |
| `Session.ListCourseMembers` | Reads the course roster |
| `Session.ListExtensions` | Lists extensions for an assignment |
| `Session.UpsertExtension` | Creates or updates the supplied dates for a student's extension |
| `Session.UpdateAssignmentDates` | Sets the full assignment window. Nil dates clear the corresponding fields |
| `Session.UpdateAssignmentTitle` | Changes an assignment's title |
| `Session.UpdateAutograderImage` | Updates the autograder image for a programming assignment |
| `Session.UploadSubmission` | Uploads files and returns the submission URL |
| `Session.Logout` | Ends the current session |

- Staff operations require the signed-in account to have the corresponding course permissions. Login supports Gradescope credentials. Institutional SSO and MFA flows are outside the SDK's scope.
- Use `Config.BaseURL` for an alternate Gradescope origin. `Config.Timeout` and `Config.Transport` configure HTTP behavior.
- A missing release date, deadline, late deadline, or grade is represented by `nil`. Some student assignment rows also lack a link and an ID.
- Assignment timestamps retain an explicit UTC offset. Timestamp strings without an offset use UTC, except for extension timestamps accompanied by a course timezone. Pass times in the course's timezone to `UpdateAssignmentDates`, which sends local wall-clock times.
- Use `errors.Is` with `ErrInvalidCredentials`, `ErrNotAuthenticated`, `ErrForbidden`, or `ErrUnexpectedPage`. Use `errors.As` to inspect an `*HTTPError`.

## Development

```sh
go test ./...
go vet ./...
```

The tests simulate Gradescope over an in-memory HTTP transport. They exercise concurrent sign-in, per-account reads, redirects, logout isolation, staff operations, and submission uploads.

## Attribution and license

Adapted from [nyuoss/gradescope-api](https://github.com/nyuoss/gradescope-api) by Susmitha Kusuma, Berry Liu, Margaret Jagger, Calvin Tian, Kevin Zheng, and project contributors. See [LICENSE](LICENSE) for the original MIT license.
