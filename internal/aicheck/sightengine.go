package aicheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"strings"
)

// Sightengine estimates from the pixels how likely a picture is AI-made, by any company's model. It needs
// no labels, so it also works on photos sent through Telegram. Its free plan has a limited number of
// checks per day and month.
// https://sightengine.com/docs/ai-generated-image-detection
type Sightengine struct {
	user, secret string
	url          string
	client       *http.Client
}

// NewSightengine returns a checker using the API user and secret of a Sightengine account.
func NewSightengine(user, secret string) *Sightengine {
	return &Sightengine{user: user, secret: secret, url: "https://api.sightengine.com/1.0/check.json", client: newClient()}
}

// Name implements Checker.
func (*Sightengine) Name() string { return "Sightengine" }

// Limited implements limited.
func (*Sightengine) Limited() bool { return true }

const (
	sightengineMax    = 12 << 20 // bytes in a picture
	sightengineLikely = 0.8      // what they advise when a wrong accusation is bad
	sightengineMaybe  = 0.5
)

type sightengineResponse struct {
	Status string `json:"status"`
	Type   struct {
		AI *float64 `json:"ai_generated"`
	} `json:"type"`
	Error struct {
		Type string `json:"type"`
		Code int    `json:"code"`
	} `json:"error"`
}

// Check implements Checker.
func (s *Sightengine) Check(ctx context.Context, img []byte) (Result, error) {
	mime, err := mimeType(img)
	if err != nil {
		return Result{}, err
	}
	if len(img) > sightengineMax {
		return Result{}, apiError("the picture is larger than 12 MB")
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for _, f := range [][2]string{{"models", "genai"}, {"api_user", s.user}, {"api_secret", s.secret}} {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return Result{}, err
		}
	}
	part, err := w.CreateFormFile("media", "picture."+strings.TrimPrefix(mime, "image/"))
	if err != nil {
		return Result{}, err
	}
	if _, err := part.Write(img); err != nil {
		return Result{}, err
	}
	if err := w.Close(); err != nil {
		return Result{}, err
	}
	status, data, err := post(ctx, s.client, s.url, http.Header{"Content-Type": {w.FormDataContentType()}}, body.Bytes())
	if err != nil {
		return Result{}, err
	}
	var resp sightengineResponse
	parsed := json.Unmarshal(data, &resp) == nil
	if status != http.StatusOK || parsed && resp.Status == "failure" {
		return Result{}, resp.problem(status)
	}
	if !parsed || resp.Type.AI == nil {
		return Result{}, apiError("unexpected answer from Sightengine")
	}
	return sightengineResult(*resp.Type.AI), nil
}

func sightengineResult(score float64) Result {
	r := Result{Detail: fmt.Sprintf("%.0f%% likely AI-made", math.Floor(score*100))}
	switch {
	case score >= sightengineLikely:
		r.Level = Likely
	case score >= sightengineMaybe:
		r.Level = Possible
	}
	return r
}

// problem explains why a check failed. The codes are in their docs.
func (resp sightengineResponse) problem(status int) error {
	switch resp.Error.Code {
	case 1:
		return apiError("SIGHTENGINE_API_USER or SIGHTENGINE_API_SECRET is wrong")
	case 30:
		return spentError{SpentMonth, "this month's free checks are used up"}
	case 32:
		return spentError{SpentDay, "today's free checks are used up, try again tomorrow"}
	case 14:
		return apiError("the picture is too large")
	case 16:
		return apiError("the picture is too small")
	}
	if resp.Error.Type == "media_error" {
		return apiError("Sightengine refused the file")
	}
	return statusError(status, nil)
}
