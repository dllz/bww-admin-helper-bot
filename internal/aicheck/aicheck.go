// Package aicheck looks for signs that a picture was made with AI.
//
// It asks services that offer an API for this (OpenAI, Google and Sightengine) and reads the labels
// in the file itself. None of these can prove a picture is not AI-made: they only find what a
// company's own tools left behind, or how likely it looks.
package aicheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Level is how strongly a check points to AI.
type Level int

// The levels, weakest first.
const (
	None Level = iota
	Possible
	Likely
)

// Result is the outcome of one check.
type Result struct {
	Checker string
	Level   Level
	Detail  string // plain text
	Err     string // why the check couldn't be done, plain text; "" if it was
	Spent   string `json:",omitempty"` // the free checks are used up for this period: SpentDay or SpentMonth
}

// The periods free checks can be used up for.
const (
	SpentDay   = "day"
	SpentMonth = "month"
)

// spentError says that the free checks are used up.
type spentError struct{ period, text string }

func (e spentError) Error() string { return e.text }

// Checker is one company's detection API.
type Checker interface {
	Name() string
	Check(ctx context.Context, img []byte) (Result, error)
}

// limited is implemented by checkers with few checks to spend. They are only asked when the others
// don't already say that a picture is likely AI.
type limited interface{ Limited() bool }

func isLimited(c Checker) bool {
	l, ok := c.(limited)
	return ok && l.Limited()
}

// Run asks every checker and reads the file's own labels. before has the results of an earlier run, or
// nil: checks that worked then aren't done again. A failed check becomes a Result with Err set.
func Run(ctx context.Context, img []byte, checkers []Checker, before []Result) []Result {
	out := make([]Result, len(checkers)+1)
	out[len(checkers)] = FileLabels(img)
	ask := func(which func(Checker) bool) {
		var wg sync.WaitGroup
		for i, c := range checkers {
			if !which(c) {
				continue
			}
			if j := slices.IndexFunc(before, func(r Result) bool { return r.Checker == c.Name() && r.Err == "" }); j >= 0 {
				out[i] = before[j]
				continue
			}
			wg.Go(func() {
				r, err := c.Check(ctx, img)
				if err != nil {
					r = Result{Err: shortError(err)}
					var spent spentError
					if errors.As(err, &spent) {
						r.Spent = spent.period
					}
				}
				r.Checker = c.Name()
				out[i] = r
			})
		}
		wg.Wait()
	}
	ask(func(c Checker) bool { return !isLimited(c) })
	if Highest(out) < Likely {
		ask(isLimited)
	}
	return slices.DeleteFunc(out, func(r Result) bool { return r.Checker == "" }) // those not asked
}

// Highest is the strongest level any check found.
func Highest(rs []Result) Level {
	top := None
	for _, r := range rs {
		top = max(top, r.Level)
	}
	return top
}

// Failed reports whether any check couldn't be done.
func Failed(rs []Result) bool {
	for _, r := range rs {
		if r.Err != "" {
			return true
		}
	}
	return false
}

// apiError is an error that is safe and useful to show to staff.
type apiError string

func (e apiError) Error() string { return string(e) }

func shortError(err error) string {
	var api apiError
	var spent spentError
	switch {
	case errors.As(err, &spent):
		return spent.text
	case errors.As(err, &api):
		return string(api)
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	}
	return "couldn't be reached"
}

var errFormat = apiError("only JPEG, PNG and WebP can be checked")

// mimeType is the picture's type, if the APIs accept it.
func mimeType(img []byte) (string, error) {
	switch t := http.DetectContentType(img); t {
	case "image/jpeg", "image/png", "image/webp":
		return t, nil
	}
	return "", errFormat
}

const (
	attempts    = 3
	maxWait     = 15 * time.Second
	maxResponse = 1 << 20
)

// retryPause is the wait before the first retry; it doubles each time. Tests shorten it.
var retryPause = 2 * time.Second

func newClient() *http.Client { return &http.Client{Timeout: 45 * time.Second} }

// post sends body and returns the answer, trying again when the API is busy or briefly down.
func post(ctx context.Context, client *http.Client, url string, header http.Header, body []byte) (int, []byte, error) {
	pause := retryPause
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header = header.Clone()
		status, data, retryAfter, err := send(client, req)
		busy := status == http.StatusTooManyRequests || status >= 500
		if err != nil || !busy || attempt == attempts {
			return status, data, err
		}
		wait := pause
		if retryAfter > 0 {
			wait = min(retryAfter, maxWait)
		}
		pause *= 2
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}
}

func send(client *http.Client, req *http.Request) (status int, data []byte, retryAfter time.Duration, err error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return 0, nil, 0, err
	}
	if s, convErr := strconv.Atoi(resp.Header.Get("Retry-After")); convErr == nil {
		retryAfter = time.Duration(s) * time.Second
	}
	return resp.StatusCode, data, retryAfter, nil
}

// statusError explains an HTTP error; known has the API's own reasons by status.
func statusError(status int, known map[int]string) error {
	if s, ok := known[status]; ok {
		return apiError(s)
	}
	if status == http.StatusTooManyRequests {
		return apiError("rate limit reached, try again later")
	}
	return apiError(fmt.Sprintf("the API answered with error %d", status))
}
