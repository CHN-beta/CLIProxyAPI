package common

import "testing"

func TestNormalizeInputAudioMIMEType(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty defaults to wav", input: "", want: "audio/wav"},
		{name: "whitespace defaults to wav", input: "   ", want: "audio/wav"},
		{name: "wav", input: "wav", want: "audio/wav"},
		{name: "x-wav", input: "x-wav", want: "audio/wav"},
		{name: "wave", input: "wave", want: "audio/wav"},
		{name: "audio/x-wav", input: "audio/x-wav", want: "audio/wav"},
		{name: "mp3", input: "mp3", want: "audio/mpeg"},
		{name: "mpeg", input: "mpeg", want: "audio/mpeg"},
		{name: "audio/mp3", input: "audio/mp3", want: "audio/mpeg"},
		{name: "mp4", input: "mp4", want: "audio/mp4"},
		{name: "m4a", input: "m4a", want: "audio/mp4"},
		{name: "x-m4a", input: "x-m4a", want: "audio/mp4"},
		{name: "audio/x-m4a", input: "audio/x-m4a", want: "audio/mp4"},
		{name: "ogg", input: "ogg", want: "audio/ogg"},
		{name: "opus", input: "opus", want: "audio/opus"},
		{name: "webm", input: "webm", want: "audio/webm"},
		{name: "webm with codecs param", input: "audio/webm;codecs=opus", want: "audio/webm"},
		{name: "ogg with spaced codecs param", input: "  AUDIO/OGG ; codecs=opus  ", want: "audio/ogg"},
		{name: "mp4 with codecs param", input: "audio/mp4;codecs=mp4a.40.2", want: "audio/mp4"},
		{name: "flac", input: "flac", want: "audio/flac"},
		{name: "x-flac", input: "audio/x-flac", want: "audio/flac"},
		{name: "aac", input: "aac", want: "audio/aac"},
		{name: "aiff", input: "aiff", want: "audio/aiff"},
		{name: "aif", input: "aif", want: "audio/aiff"},
		{name: "x-aiff", input: "audio/x-aiff", want: "audio/aiff"},
		{name: "leading dot uppercase", input: " .M4A ", want: "audio/mp4"},
		{name: "pcm16", input: "pcm16", want: "audio/pcm"},
		{name: "pcm", input: "pcm", want: "audio/pcm"},
		{name: "g711_ulaw", input: "g711_ulaw", want: "audio/basic"},
		{name: "g711_alaw", input: "g711_alaw", want: "audio/basic"},
		{name: "unknown format passthrough", input: "amr", want: "audio/amr"},
		{name: "unknown format with prefix and case", input: " AUDIO/3GPP ; rate=8000 ", want: "audio/3gpp"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeInputAudioMIMEType(tc.input); got != tc.want {
				t.Fatalf("NormalizeInputAudioMIMEType(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}
