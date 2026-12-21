package aicheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
)

// OpenAI checks for OpenAI's own marks: signed Content Credentials (C2PA) and the SynthID watermark.
// It doesn't recognise pictures from other companies.
// https://developers.openai.com/api/docs/guides/content-provenance
type OpenAI struct {
	key    string
	url    string
	client *http.Client
}

// NewOpenAI returns a checker using an OpenAI API key.
func NewOpenAI(key string) *OpenAI {
	return &OpenAI{key: key, url: "https://api.openai.com/v1/content_provenance_checks", client: newClient()}
}

// Name implements Checker.
func (*OpenAI) Name() string { return "OpenAI" }

type openAIResponse struct {
	Results []struct {
		Type            string `json:"type"`
		Outcome         string `json:"outcome"`
		ValidationState string `json:"validation_state"`
		Issuer          string `json:"issuer"`
		Model           string `json:"model"`
	} `json:"results"`
}

// Check implements Checker.
func (o *OpenAI) Check(ctx context.Context, img []byte) (Result, error) {
	mime, err := mimeType(img)
	if err != nil {
		return Result{}, err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="file"; filename="picture.%s"`, strings.TrimPrefix(mime, "image/"))},
		"Content-Type":        {mime},
	})
	if err != nil {
		return Result{}, err
	}
	if _, err := part.Write(img); err != nil {
		return Result{}, err
	}
	if err := w.Close(); err != nil {
		return Result{}, err
	}
	status, data, err := post(ctx, o.client, o.url, http.Header{
		"Authorization": {"Bearer " + o.key}, "Content-Type": {w.FormDataContentType()},
	}, body.Bytes())
	if err != nil {
		return Result{}, err
	}
	if status != http.StatusOK {
		return Result{}, statusError(status, map[int]string{
			http.StatusBadRequest:   "OpenAI refused the file",
			http.StatusUnauthorized: "OPENAI_API_KEY is wrong",
			http.StatusForbidden:    "the OpenAI key isn't allowed to use this check",
			http.StatusNotFound:     "the OpenAI organization has no access to this check",
		})
	}
	var resp openAIResponse
	if err := json.Unmarshal(data, &resp); err != nil || len(resp.Results) == 0 {
		return Result{}, apiError("unexpected answer from OpenAI")
	}
	return resp.result(), nil
}

func (resp openAIResponse) result() Result {
	names := map[string]string{"c2pa": "Content Credentials", "synthid": "SynthID watermark"}
	var found []string
	signer := ""
	for _, r := range resp.Results {
		if r.Type == "c2pa" && (r.ValidationState == "trusted" || r.ValidationState == "valid") {
			signer = r.Issuer
		}
		if r.Outcome != "detected" {
			continue
		}
		name := names[r.Type]
		if name == "" {
			name = r.Type
		}
		if r.Model != "" {
			name += ", " + r.Model
		}
		found = append(found, name)
	}
	switch {
	case len(found) > 0:
		return Result{Level: Likely, Detail: "made with OpenAI (" + strings.Join(found, "; ") + ")"}
	case signer != "":
		return Result{Detail: "no OpenAI marks; Content Credentials signed by " + signer}
	}
	return Result{Detail: "no OpenAI marks"}
}
