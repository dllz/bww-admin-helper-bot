package aicheck

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSightengineRequest(t *testing.T) {
	s := NewSightengine("user", "secret")
	s.url = server(t, func(w http.ResponseWriter, r *http.Request) {
		f, fh, err := r.FormFile("media")
		if err != nil {
			t.Error(err)
			return
		}
		got, _ := io.ReadAll(f)
		if r.FormValue("models") != "genai" || r.FormValue("api_user") != "user" || r.FormValue("api_secret") != "secret" || r.URL.RawQuery != "" ||
			fh.Filename != "picture.png" || string(got) != string(png) {
			t.Errorf("request: %v %v", r.Form, fh)
		}
		_, _ = io.WriteString(w, `{"status":"success","type":{"ai_generated":0.929}}`)
	})
	r, err := s.Check(context.Background(), png)
	if err != nil || r.Level != Likely || r.Detail != "92% likely AI-made" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSightengineAnswers(t *testing.T) {
	failure := func(typ, code string) string {
		return `{"status":"failure","error":{"type":"` + typ + `","code":` + code + `,"message":"x"}}`
	}
	for _, c := range []struct {
		status int
		body   string
		level  Level
		err    string
	}{
		{200, `{"status":"success","type":{"ai_generated":0.001}}`, None, ""},
		{200, `{"status":"success","type":{"ai_generated":0.6}}`, Possible, ""},
		{200, `{"status":"success","type":{"ai_generated":0.8}}`, Likely, ""},
		{200, `{"status":"success"}`, None, "unexpected"},
		{200, "<html>", None, "unexpected"},
		{401, failure("credentials_error", "1"), None, "is wrong"},
		{400, failure("usage_limit", "30"), None, "this month's free checks"},
		{400, failure("usage_limit", "32"), None, "today's free checks"},
		{400, failure("media_error", "10"), None, "refused the file"},
		{429, failure("usage_limit", "33"), None, "rate limit"},
		{500, "", None, "error 500"},
	} {
		s := NewSightengine("user", "secret")
		s.url = server(t, answer(c.status, c.body))
		r, err := s.Check(context.Background(), png)
		if r.Level != c.level || (err == nil) != (c.err == "") || err != nil && !strings.Contains(shortError(err), c.err) {
			t.Errorf("%d %s: %+v %v", c.status, c.body, r, err)
		}
	}
	s := NewSightengine("user", "secret")
	s.url = server(t, answer(400, failure("usage_limit", "30")))
	if rs := Run(context.Background(), png, []Checker{s}, nil); rs[0].Spent != SpentMonth || rs[0].Err == "" {
		t.Errorf("%+v", rs)
	}
	if _, err := NewSightengine("u", "s").Check(context.Background(), append([]byte(png), make([]byte, sightengineMax)...)); err == nil {
		t.Error("too large")
	}
}

type countingChecker struct {
	name   string
	spends bool
	result Result
	err    error
	calls  int
}

func (c *countingChecker) Name() string  { return c.name }
func (c *countingChecker) Limited() bool { return c.spends }
func (c *countingChecker) Check(context.Context, []byte) (Result, error) {
	c.calls++
	return c.result, c.err
}

func TestLimitedChecksAreSaved(t *testing.T) {
	free, few := &countingChecker{name: "free"}, &countingChecker{name: "few", spends: true}
	all := []Checker{few, free}
	first := Run(context.Background(), png, all, nil)
	if free.calls != 1 || few.calls != 1 || len(first) != 3 {
		t.Fatalf("%d %d %+v", free.calls, few.calls, first)
	}
	first[1].Err = "timed out" // only that one is repeated
	if Run(context.Background(), png, all, first); free.calls != 2 || few.calls != 1 {
		t.Fatalf("spent a check again: %d %d", free.calls, few.calls)
	}
	free.result.Level = Likely
	if got := Run(context.Background(), png, all, nil); few.calls != 1 || len(got) != 2 {
		t.Fatalf("asked although it's clear already: %d %+v", few.calls, got)
	}
}
