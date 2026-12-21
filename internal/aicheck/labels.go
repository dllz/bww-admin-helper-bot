package aicheck

import "bytes"

// labels are texts AI tools write into the files they make. "trainedAlgorithmicMedia" is the
// standard (IPTC) term, used in Content Credentials and XMP by OpenAI, Google, Adobe, Microsoft,
// Midjourney and others.
var labels = []struct {
	text   string
	detail string
}{
	{"compositeWithTrainedAlgorithmicMedia", "labelled as partly AI-made"},
	{"trainedAlgorithmicMedia", "labelled as AI-made"},
	{"Made with Google AI", "labelled as made with Google AI"},
	{"tEXtparameters\x00", "has Stable Diffusion settings in it"},
	{"tEXtworkflow\x00", "has a ComfyUI workflow in it"},
	{"tEXtSoftware\x00NovelAI", "made with NovelAI"},
}

// FileLabels looks for AI labels in the file itself. They aren't verified and are easy to remove
// (Telegram removes them from anything sent as a photo), so finding none says little.
func FileLabels(img []byte) Result {
	r := Result{Checker: "File"}
	for _, l := range labels {
		if bytes.Contains(img, []byte(l.text)) {
			r.Level, r.Detail = Likely, l.detail
			return r
		}
	}
	r.Detail = "no AI labels"
	return r
}
