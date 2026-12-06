package common

import "strings"

// NormalizeInputAudioMIMEType normalizes an audio format string or MIME type
// (such as "mp3", "m4a", ".wav", or "audio/webm;codecs=opus") into a canonical
// audio/* MIME type.
func NormalizeInputAudioMIMEType(audioFormat string) string {
	f := strings.ToLower(strings.TrimSpace(audioFormat))
	if idx := strings.IndexByte(f, ';'); idx >= 0 {
		f = strings.TrimSpace(f[:idx])
	}
	f = strings.TrimPrefix(f, "audio/")
	f = strings.TrimPrefix(f, ".")
	switch f {
	case "", "wav", "x-wav", "wave":
		return "audio/wav"
	case "mp3", "mpeg":
		return "audio/mpeg"
	case "mp4", "m4a", "x-m4a":
		return "audio/mp4"
	case "ogg":
		return "audio/ogg"
	case "opus":
		return "audio/opus"
	case "webm":
		return "audio/webm"
	case "flac", "x-flac":
		return "audio/flac"
	case "aac":
		return "audio/aac"
	case "aiff", "aif", "x-aiff":
		return "audio/aiff"
	case "pcm16", "pcm":
		return "audio/pcm"
	case "g711_ulaw", "g711_alaw":
		return "audio/basic"
	default:
		return "audio/" + f
	}
}
