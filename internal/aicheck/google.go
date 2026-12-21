package aicheck

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

// Google uses Google Cloud's Verify AI: how likely the picture is AI-made (by any company's model)
// and its Content Credentials. Google gives access to it on request.
// https://docs.cloud.google.com/gemini/platform/models/safety/verify-ai
type Google struct {
	project string
	url     string
	tokens  oauth2.TokenSource
	client  *http.Client
}

// NewGoogle returns a checker using a service account key (the JSON file's contents).
// project is only needed when it differs from the key's own project.
func NewGoogle(serviceAccountJSON []byte, project string) (*Google, error) {
	var key struct {
		Type       string `json:"type"`
		Project    string `json:"project_id"`
		Email      string `json:"client_email"`
		PrivateKey string `json:"private_key"`
		KeyID      string `json:"private_key_id"`
		TokenURI   string `json:"token_uri"`
	}
	if err := json.Unmarshal(serviceAccountJSON, &key); err != nil {
		return nil, errors.New("not a JSON key file")
	}
	if key.Type != "service_account" || key.Email == "" || key.PrivateKey == "" {
		return nil, errors.New("not a service account key")
	}
	if project == "" {
		project = key.Project
	}
	if project == "" {
		return nil, errors.New("the key has no project_id; set GOOGLE_CLOUD_PROJECT")
	}
	if key.TokenURI == "" {
		key.TokenURI = "https://oauth2.googleapis.com/token"
	}
	client := newClient()
	conf := &jwt.Config{
		Email: key.Email, PrivateKey: []byte(key.PrivateKey), PrivateKeyID: key.KeyID, TokenURL: key.TokenURI,
		Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
	}
	return &Google{
		project: project,
		url: "https://aiplatform.googleapis.com/v1/projects/" + url.PathEscape(project) +
			"/locations/global/publishers/google/models/ai-content-detection:detectContent",
		tokens: conf.TokenSource(context.WithValue(context.Background(), oauth2.HTTPClient, client)),
		client: client,
	}, nil
}

// Name implements Checker.
func (*Google) Name() string { return "Google" }

type googleManifest struct {
	CreationTypes      []string `json:"creationTypes"`
	Actions            []string `json:"actions"`
	SignerOrganization string   `json:"signerOrganization"`
}

type googleResponse struct {
	Likelihood string `json:"aiGeneratedLikelihood"`
	C2PA       []struct {
		Outcome  string          `json:"outcome"`
		Manifest *googleManifest `json:"manifest"`
	} `json:"c2pa"`
}

// Check implements Checker.
func (g *Google) Check(ctx context.Context, img []byte) (Result, error) {
	mime, err := mimeType(img)
	if err != nil {
		return Result{}, err
	}
	body, err := json.Marshal(map[string]any{"content": map[string]any{"parts": []any{
		map[string]any{"inlineData": map[string]string{"mimeType": mime, "data": base64.StdEncoding.EncodeToString(img)}},
	}}})
	if err != nil {
		return Result{}, err
	}
	token, err := g.tokens.Token()
	if err != nil {
		return Result{}, apiError("couldn't sign in with the Google service account")
	}
	status, data, err := post(ctx, g.client, g.url, http.Header{
		"Authorization": {"Bearer " + token.AccessToken}, "Content-Type": {"application/json"}, "X-Goog-User-Project": {g.project},
	}, body)
	if err != nil {
		return Result{}, err
	}
	if status != http.StatusOK {
		return Result{}, statusError(status, map[int]string{
			http.StatusBadRequest: "Google refused the file",
			http.StatusForbidden:  googleRefusal(data),
			http.StatusNotFound:   googleRefusal(nil),
		})
	}
	var resp googleResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return Result{}, apiError("unexpected answer from Google")
	}
	return resp.result()
}

// googleRefusal says why Google doesn't let this project use the check.
func googleRefusal(data []byte) string {
	var resp struct {
		Error struct {
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &resp)
	for _, d := range resp.Error.Details {
		switch d.Reason {
		case "BILLING_DISABLED":
			return "billing is off for the Google Cloud project, and Google requires it for this check"
		case "SERVICE_DISABLED":
			return "the Vertex AI API (aiplatform.googleapis.com) isn't enabled for the Google Cloud project"
		case "IAM_PERMISSION_DENIED":
			return "the Google service account is missing a role (Agent Platform User and Service Usage Consumer)"
		}
	}
	return "no access to Google's Verify AI (it has to be requested for the project)"
}

var googleLevels = map[string]struct {
	level Level
	text  string
}{
	"VERY_HIGH": {Likely, "AI likelihood very high"},
	"HIGH":      {Likely, "AI likelihood high"},
	"MEDIUM":    {Possible, "AI likelihood medium"},
	"LOW":       {None, "AI likelihood low"},
	"VERY_LOW":  {None, "AI likelihood very low"},
}

func (resp googleResponse) result() (Result, error) {
	l, known := googleLevels[resp.Likelihood]
	r := Result{Level: l.level}
	var parts []string
	if known {
		parts = append(parts, l.text)
	}
	for _, c := range resp.C2PA {
		if c.Outcome != "VALID_MANIFEST" || c.Manifest == nil {
			continue
		}
		level, text := c.Manifest.verdict()
		if c.Manifest.SignerOrganization != "" {
			text += " (signed by " + c.Manifest.SignerOrganization + ")"
		}
		r.Level = max(r.Level, level)
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return Result{}, apiError("Google gave no answer for this picture")
	}
	r.Detail = strings.Join(parts, "; ")
	return r, nil
}

// verdict reads what valid Content Credentials say. A signature alone means nothing:
// cameras sign real photos too.
func (m *googleManifest) verdict() (Level, string) {
	level, text := None, "has Content Credentials"
	for _, t := range m.CreationTypes {
		switch t {
		case "FULLY_GENAI_CREATION":
			return Likely, "Content Credentials say it's AI-made"
		case "PARTLY_GENAI_CREATION":
			level, text = Likely, "Content Credentials say it's partly AI-made"
		case "REAL_LIFE_CAPTURE":
			if level == None {
				text = "Content Credentials say it's a camera photo"
			}
		}
	}
	if level == None {
		for _, a := range m.Actions {
			if strings.Contains(a, "USING_GENAI_") { // not USING_NON_GENAI_
				return Possible, "Content Credentials say it was edited with AI"
			}
		}
	}
	return level, text
}
