// SPDX-License-Identifier: GPL-3.0-or-later

package category

import "testing"

func TestOf(t *testing.T) {
	for _, tc := range []struct {
		name  string
		types []string
		want  string
	}{
		{"clip.mp4", nil, Video},
		{"CLIP.MKV", nil, Video},
		{"master.m3u8", nil, Video},
		{"song.flac", nil, Music},
		{"report.pdf", nil, Documents},
		{"notes.docx", nil, Documents},
		{"setup.exe", nil, Programs},
		{"photo.jpeg", nil, Images},
		{"backup.tar.gz", nil, Compressed},
		{"ubuntu.iso", nil, Compressed},
		{"sensor.bin", nil, Other},
		{"noextension", nil, Other},
		{"", nil, Other},
		{"v1.2", nil, Other},
		// The extension wins over the content type: servers often send the wrong one.
		{"song.mp3", []string{"video/mp4"}, Music},
		// Without an extension that says something, the first content type that does.
		{"noextension", []string{"", "video/mp4; codecs=avc1"}, Video},
		{"get.php", []string{"application/octet-stream", "image/png"}, Images},
		{"download", []string{"application/vnd.openxmlformats-officedocument.wordprocessingml.document"}, Documents},
		{"list", []string{"application/vnd.apple.mpegurl"}, Video},
		{"list", []string{"audio/mpegurl"}, Video}, // a playlist, whatever its main type says
		{"page", []string{"text/html; charset=utf-8"}, Other},
		{"broken", []string{"not a type"}, Other},
	} {
		if got := Of(tc.name, tc.types...); got != tc.want {
			t.Errorf("Of(%q, %q) = %q, want %q", tc.name, tc.types, got, tc.want)
		}
	}
}

// Files that run when they are opened are programs, so the window asks first.
func TestWhatRunsIsAProgram(t *testing.T) {
	for _, name := range []string{"a.scr", "a.bat", "a.cmd", "a.ps1", "a.vbs", "a.js", "a.hta", "a.lnk", "a.reg", "a.jar", "a.msi", "a.com", "a.pdf.exe"} {
		if got := Of(name, "video/mp4"); got != Programs {
			t.Errorf("Of(%q) = %q, want %q", name, got, Programs)
		}
	}
}

func TestFolder(t *testing.T) {
	if Folder(Video) != "Video" || Folder(Compressed) != "Compressed" || Folder("") != "Other" || Folder("nonsense") != "Other" {
		t.Fatal("wrong folder names")
	}
	seen := map[string]bool{}
	for _, c := range byExtension {
		seen[c] = true
	}
	if len(seen) != len(folders)-1 { // every one but Other has extensions
		t.Fatalf("%d categories have extensions, of %d", len(seen), len(folders))
	}
}
