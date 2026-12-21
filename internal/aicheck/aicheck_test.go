package aicheck

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var png = []byte("\x89PNG\r\n\x1a\n....")

func init() { retryPause = time.Millisecond }

func server(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestOpenAIRequest(t *testing.T) {
	o := NewOpenAI("key")
	o.url = server(t, func(w http.ResponseWriter, r *http.Request) {
		f, fh, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		got, _ := io.ReadAll(f)
		if r.Header.Get("Authorization") != "Bearer key" || fh.Header.Get("Content-Type") != "image/png" || string(got) != string(png) {
			t.Errorf("request: %v %v", r.Header, fh.Header)
		}
		_, _ = io.WriteString(w, `{"results":[{"type":"c2pa","outcome":"not_detected","validation_state":"not_present","issuer":null},
			{"type":"synthid","outcome":"detected","model":null}]}`)
	})
	r, err := o.Check(context.Background(), png)
	if err != nil || r.Level != Likely || !strings.Contains(r.Detail, "SynthID") {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestOpenAIAnswers(t *testing.T) {
	cases := []struct {
		status       int
		body, detail string
		err          string
	}{
		{200, `{"results":[{"type":"c2pa","outcome":"not_detected","validation_state":"trusted","issuer":"Sony"},{"type":"synthid","outcome":"not_detected"}]}`, "signed by Sony", ""},
		{200, `{"results":[{"type":"synthid","outcome":"not_detected"}]}`, "no OpenAI marks", ""},
		{200, `{"results":[]}`, "", "unexpected"},
		{200, `<html>`, "", "unexpected"},
		{401, `{"error":{"message":"Incorrect API key provided: key"}}`, "", "OPENAI_API_KEY is wrong"},
		{404, `{}`, "", "no access"},
		{429, `{}`, "", "rate limit"},
		{500, `{}`, "", "error 500"},
	}
	for _, c := range cases {
		o := NewOpenAI("key")
		o.url = server(t, answer(c.status, c.body))
		r, err := o.Check(context.Background(), png)
		if c.err != "" {
			if err == nil || !strings.Contains(shortError(err), c.err) {
				t.Errorf("%d %s: got error %v", c.status, c.body, err)
			}
			continue
		}
		if err != nil || r.Level != None || !strings.Contains(r.Detail, c.detail) {
			t.Errorf("%d %s: %+v %v", c.status, c.body, r, err)
		}
	}
}

func TestRetriesWhenBusy(t *testing.T) {
	calls := 0
	o := NewOpenAI("key")
	o.url = server(t, func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls < 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if _, _, err := r.FormFile("file"); err != nil {
			t.Error("the retry lost the picture:", err)
		}
		_, _ = io.WriteString(w, `{"results":[{"type":"synthid","outcome":"not_detected"}]}`)
	})
	if _, err := o.Check(context.Background(), png); err != nil || calls != 3 {
		t.Fatalf("%d calls, %v", calls, err)
	}
}

func serviceAccount(t *testing.T, tokenURL string) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "proj", "client_email": "bot@example.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": tokenURL})
	return b
}

func TestGoogleRequest(t *testing.T) {
	tokenURL := server(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"tok","token_type":"Bearer","expires_in":3600}`)
	})
	g, err := NewGoogle(serviceAccount(t, tokenURL), "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.url, "/v1/projects/proj/locations/global/publishers/google/models/ai-content-detection:detectContent") {
		t.Fatal(g.url)
	}
	g.url = server(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Content struct {
				Parts []struct {
					InlineData struct{ MimeType, Data string }
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Content.Parts) != 1 {
			t.Errorf("body: %+v %v", body, err)
			return
		}
		d := body.Content.Parts[0].InlineData
		if d.MimeType != "image/png" || d.Data != base64.StdEncoding.EncodeToString(png) ||
			r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-Goog-User-Project") != "proj" {
			t.Errorf("request: %+v %v", d, r.Header)
		}
		_, _ = io.WriteString(w, `{"aiGeneratedLikelihood":"VERY_HIGH","c2pa":[{"outcome":"NOT_DETECTED"}]}`)
	})
	r, err := g.Check(context.Background(), png)
	if err != nil || r.Level != Likely || r.Detail != "AI likelihood very high" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestGoogleKey(t *testing.T) {
	for _, bad := range []string{"nope", `{"type":"authorized_user"}`, `{"type":"service_account","client_email":"a","private_key":"b"}`} {
		if _, err := NewGoogle([]byte(bad), ""); err == nil {
			t.Errorf("%s: expected an error", bad)
		}
	}
}

func TestGoogleAnswers(t *testing.T) {
	cases := []struct {
		body   string
		level  Level
		detail string
	}{
		{`{"aiGeneratedLikelihood":"MEDIUM"}`, Possible, "medium"},
		{`{"aiGeneratedLikelihood":"LOW","c2pa":[{"outcome":"VALID_MANIFEST","manifest":{"creationTypes":["FULLY_GENAI_CREATION"],"signerOrganization":"Adobe"}}]}`, Likely, "AI-made (signed by Adobe)"},
		{`{"aiGeneratedLikelihood":"LOW","c2pa":[{"outcome":"VALID_MANIFEST","manifest":{"creationTypes":["REAL_LIFE_CAPTURE"],"actions":["CROPPED_USING_NON_GENAI_TOOLS"],"signerOrganization":"Sony"}}]}`, None, "camera photo (signed by Sony)"},
		{`{"aiGeneratedLikelihood":"LOW","c2pa":[{"outcome":"VALID_MANIFEST","manifest":{"creationTypes":["REAL_LIFE_CAPTURE"],"actions":["DELETED_CONTENT_USING_GENAI_TOOLS"]}}]}`, Possible, "edited with AI"},
		{`{"aiGeneratedLikelihood":"VERY_LOW","c2pa":[{"outcome":"INVALID_MANIFEST"}]}`, None, "very low"},
	}
	for _, c := range cases {
		var resp googleResponse
		if err := json.Unmarshal([]byte(c.body), &resp); err != nil {
			t.Fatal(err)
		}
		if r, err := resp.result(); err != nil || r.Level != c.level || !strings.Contains(r.Detail, c.detail) {
			t.Errorf("%s: %+v %v", c.body, r, err)
		}
	}
	if _, err := (googleResponse{Likelihood: "AI_GENERATED_LIKELIHOOD_UNSPECIFIED"}).result(); err == nil {
		t.Error("no answer must not look like a clean one")
	}
}

func TestFileLabels(t *testing.T) {
	cases := map[string]Level{
		"..digitalsourcetype/trainedAlgorithmicMedia..": Likely,
		"..compositeWithTrainedAlgorithmicMedia..":      Likely,
		"tEXtparameters\x00a wolf\nSteps: 20":           Likely,
		"..c2pa..digitalCapture..":                      None,
		"plain":                                         None,
	}
	for in, want := range cases {
		if r := FileLabels([]byte(in)); r.Level != want || r.Detail == "" {
			t.Errorf("%q: %+v", in, r)
		}
	}
}

func TestRunKeepsGoingWhenACheckFails(t *testing.T) {
	down := NewOpenAI("key")
	down.url = "http://127.0.0.1:1"
	rs := Run(context.Background(), append(png[:len(png):len(png)], "trainedAlgorithmicMedia"...), []Checker{down}, nil)
	if len(rs) != 2 || rs[0].Checker != "OpenAI" || rs[0].Err != "couldn't be reached" || !Failed(rs) || Highest(rs) != Likely {
		t.Fatalf("%+v", rs)
	}
	if rs := Run(context.Background(), []byte("GIF89a"), []Checker{down}, nil); !strings.Contains(rs[0].Err, "JPEG") {
		t.Fatalf("%+v", rs)
	}
}

func TestGoogleRefusal(t *testing.T) {
	for reason, want := range map[string]string{"BILLING_DISABLED": "billing is off", "SERVICE_DISABLED": "isn't enabled",
		"IAM_PERMISSION_DENIED": "missing a role", "OTHER": "has to be requested"} {
		if got := googleRefusal([]byte(`{"error":{"details":[{"links":[]},{"reason":"` + reason + `"}]}}`)); !strings.Contains(got, want) {
			t.Errorf("%s: %s", reason, got)
		}
	}
	if got := googleRefusal([]byte("<html>")); !strings.Contains(got, "has to be requested") {
		t.Error(got)
	}
}
