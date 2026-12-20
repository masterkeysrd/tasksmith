package mime

import "testing"

func TestDetectAndSVGTextPath(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		data     []byte
		wantOK   bool
		wantMIME string
		wantKind Kind
	}{
		{
			name:     "png",
			filename: "shot.png",
			data:     []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0},
			wantOK:   true,
			wantMIME: "image/png",
			wantKind: KindImage,
		},
		{
			name:     "jpeg",
			filename: "photo.jpg",
			data:     []byte{0xff, 0xd8, 0xff, 0xe0, 0},
			wantOK:   true,
			wantMIME: "image/jpeg",
			wantKind: KindImage,
		},
		{
			name:     "webp",
			filename: "pic.webp",
			data:     []byte("RIFF\x00\x00\x00\x00WEBP"),
			wantOK:   true,
			wantMIME: "image/webp",
			wantKind: KindImage,
		},
		{
			name:     "gif",
			filename: "anim.gif",
			data:     []byte("GIF89a\x01\x00"),
			wantOK:   true,
			wantMIME: "image/gif",
			wantKind: KindImage,
		},
		{
			name:     "pdf",
			filename: "spec.pdf",
			data:     []byte("%PDF-1.7\n"),
			wantOK:   true,
			wantMIME: "application/pdf",
			wantKind: KindPDF,
		},
		{
			name:     "wav",
			filename: "clip.wav",
			data:     []byte("RIFF\x00\x00\x00\x00WAVEfmt "),
			wantOK:   true,
			wantMIME: "audio/wav",
			wantKind: KindAudio,
		},
		{
			name:     "mp3 id3",
			filename: "clip.mp3",
			data:     []byte("ID3\x04\x00"),
			wantOK:   true,
			wantMIME: "audio/mpeg",
			wantKind: KindAudio,
		},
		{
			name:     "mp3 headerless",
			filename: "clip.mp3",
			data:     []byte{0xff, 0xfb, 0x90, 0x00},
			wantOK:   true,
			wantMIME: "audio/mpeg",
			wantKind: KindAudio,
		},
		{
			name:     "m4a",
			filename: "clip.m4a",
			data:     []byte("\x00\x00\x00\x20ftypM4A "),
			wantOK:   true,
			wantMIME: "audio/mp4",
			wantKind: KindAudio,
		},
		{
			name:     "ogg",
			filename: "clip.ogg",
			data:     []byte("OggS\x00\x02"),
			wantOK:   true,
			wantMIME: "audio/ogg",
			wantKind: KindAudio,
		},
		{
			name:     "flac",
			filename: "clip.flac",
			data:     []byte("fLaC\x00\x00"),
			wantOK:   true,
			wantMIME: "audio/flac",
			wantKind: KindAudio,
		},
		{
			name:     "svg stays text",
			filename: "icon.svg",
			data:     []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
			wantOK:   false,
		},
		{
			name:     "plain text",
			filename: "main.go",
			data:     []byte("package main\n"),
			wantOK:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotMIME, gotKind, ok := Detect(tc.filename, tc.data)
			if ok != tc.wantOK {
				t.Fatalf("Detect(%q) ok = %v, want %v", tc.filename, ok, tc.wantOK)
			}

			if ok && (gotMIME != tc.wantMIME || gotKind != tc.wantKind) {
				t.Fatalf(
					"Detect(%q) = (%q, %q), want (%q, %q)",
					tc.filename,
					gotMIME,
					gotKind,
					tc.wantMIME,
					tc.wantKind,
				)
			}
		})
	}
}

func TestCanonicalAndKindFor(t *testing.T) {
	if got := Canonical("IMAGE/JPG; charset=utf-8"); got != "image/jpeg" {
		t.Fatalf("Canonical = %q, want image/jpeg", got)
	}

	if got := Canonical("audio/wave"); got != "audio/wav" {
		t.Fatalf("Canonical = %q, want audio/wav", got)
	}

	if kind, ok := KindFor("audio/mp3"); !ok || kind != KindAudio {
		t.Fatalf("KindFor(audio/mp3) = (%q, %v), want (audio, true)", kind, ok)
	}

	if _, ok := KindFor("image/svg+xml"); ok {
		t.Fatal("expected image/svg+xml not to be classified as media")
	}
}

func TestVideoAndStreamableAudioMIMEs(t *testing.T) {
	tests := []struct {
		mime     string
		want     Kind
		canon    string
		wantKind bool
	}{
		{mime: "video/mp4", want: KindVideo, canon: "video/mp4", wantKind: true},
		{mime: "video/webm", want: KindVideo, canon: "video/webm", wantKind: true},
		{mime: "video/quicktime", want: KindVideo, canon: "video/quicktime", wantKind: true},
		{mime: "video/mpeg", want: KindVideo, canon: "video/mpeg", wantKind: true},
		{mime: "video/x-matroska", want: KindVideo, canon: "video/x-matroska", wantKind: true},
		{mime: "video/avi", want: KindVideo, canon: "video/x-msvideo", wantKind: true},
		{mime: "video/x-msvideo", want: KindVideo, canon: "video/x-msvideo", wantKind: true},
		{mime: "audio/pcm;rate=24000", want: KindAudio, canon: "audio/pcm", wantKind: true},
		{mime: "audio/L16", want: KindAudio, canon: "audio/l16", wantKind: true},
		{mime: "audio/opus", want: KindAudio, canon: "audio/opus", wantKind: true},
		{mime: "audio/aac", want: KindAudio, canon: "audio/aac", wantKind: true},
		{mime: "audio/mpeg", want: KindAudio, canon: "audio/mpeg", wantKind: true},
		{mime: "video/x-flv", canon: "video/x-flv"},
	}

	for _, tc := range tests {
		kind, ok := KindFor(tc.mime)
		if ok != tc.wantKind || kind != tc.want {
			t.Fatalf("KindFor(%q) = (%q, %v), want (%q, %v)", tc.mime, kind, ok, tc.want, tc.wantKind)
		}

		if got := Canonical(tc.mime); got != tc.canon {
			t.Fatalf("Canonical(%q) = %q, want %q", tc.mime, got, tc.canon)
		}
	}
}

func TestCanonicalWithParamsKeepsSampleRate(t *testing.T) {
	tests := map[string]string{
		"audio/pcm;rate=24000":        "audio/pcm;rate=24000",
		" Audio/PCM ; Rate=24000 ":    "audio/pcm;rate=24000",
		"audio/l16; rate=16000; ch=1": "audio/l16;rate=16000;ch=1",
		"audio/wave":                  "audio/wav",
		"audio/pcm;":                  "audio/pcm",
		"image/jpg":                   "image/jpeg",
		"video/avi;codec=xvid":        "video/x-msvideo;codec=xvid",
	}

	for in, want := range tests {
		if got := CanonicalWithParams(in); got != want {
			t.Fatalf("CanonicalWithParams(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExtensionCoversEverySupportedType(t *testing.T) {
	supported := []string{
		"image/png", "image/jpeg", "image/webp", "image/gif",
		"application/pdf",
		"audio/wav", "audio/mpeg", "audio/mp4", "audio/ogg", "audio/flac",
		"audio/pcm", "audio/l16", "audio/opus", "audio/aac",
		"video/mp4", "video/webm", "video/quicktime", "video/mpeg", "video/x-matroska", "video/x-msvideo",
	}

	for _, mimeType := range supported {
		if _, ok := KindFor(mimeType); !ok {
			t.Fatalf("%q is not a supported type; update the list in this test", mimeType)
		}

		if Extension(mimeType) == "" {
			t.Errorf("Extension(%q) is empty", mimeType)
		}
	}
}

func TestExtensionNormalizesInput(t *testing.T) {
	tests := map[string]string{
		"image/jpeg":                ".jpg",
		"IMAGE/JPG":                 ".jpg",
		"image/png; charset=binary": ".png",
		"audio/pcm;rate=24000":      ".pcm",
		"audio/wave":                ".wav",
		"text/plain":                "",
		"":                          "",
	}

	for in, want := range tests {
		if got := Extension(in); got != want {
			t.Errorf("Extension(%q) = %q, want %q", in, got, want)
		}
	}
}
