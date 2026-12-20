// SPDX-License-Identifier: GPL-3.0-or-later

// Package category sorts files into a fixed set of kinds (video, music, documents…), by name and
// content type. The engine uses it for the category folders (store.Settings.CategoryFolders) and
// records each job's category, which is what the desktop window filters by: the rule is only here.
package category

import (
	"mime"
	"path"
	"strings"
)

// The categories, as job records and the API name them.
const (
	Video      = "video"
	Music      = "music"
	Documents  = "documents"
	Programs   = "programs"
	Compressed = "compressed"
	Images     = "images"
	Other      = "other"
)

var folders = map[string]string{
	Video: "Video", Music: "Music", Documents: "Documents", Programs: "Programs",
	Compressed: "Compressed", Images: "Images", Other: "Other",
}

// Folder is the folder a category's files go to; "Other" for a category it doesn't know.
func Folder(category string) string {
	if f, ok := folders[category]; ok {
		return f
	}
	return folders[Other]
}

// byExtension is filled from lists, so each category reads as one line.
var byExtension = map[string]string{}

func init() {
	for category, extensions := range map[string]string{
		Video:      "mp4 m4v mkv webm mov avi wmv flv f4v mpg mpeg m2v 3gp 3g2 ts mts m2ts vob ogv rm rmvb asf divx m3u8 mpd",
		Music:      "mp3 m4a m4b aac flac wav ogg oga opus wma aif aiff ape alac weba mid midi amr",
		Documents:  "pdf doc docx docm dot dotx xls xlsx xlsm xlsb csv tsv ppt pptx pptm pps ppsx odt ods odp rtf txt md epub mobi azw azw3 djvu xps tex",
		Compressed: "zip zipx rar 7z tar gz tgz bz2 tbz2 xz txz zst tzst lz lz4 lzma cab iso img",
		Images:     "jpg jpeg jfif png gif webp avif bmp svg tif tiff ico heic heif psd raw cr2 nef dng",
		// Besides installers, whatever runs when it is opened: the window asks before opening one.
		Programs: "exe msi msix msixbundle appx appxbundle appinstaller apk xapk deb rpm dmg pkg appimage jar run bat cmd com scr pif ps1 psm1 sh vbs vbe js jse wsf wsh hta msc cpl reg lnk url application gadget",
	} {
		for _, ext := range strings.Fields(extensions) {
			byExtension[ext] = category
		}
	}
}

// byType is for the content types whose main part ("video/") doesn't say enough.
var byType = map[string]string{
	"application/pdf": Documents, "application/msword": Documents, "application/rtf": Documents, "application/epub+zip": Documents,
	"application/vnd.ms-excel": Documents, "application/vnd.ms-powerpoint": Documents, "text/plain": Documents, "text/csv": Documents,
	"application/vnd.apple.mpegurl": Video, "application/x-mpegurl": Video, "audio/mpegurl": Video, "audio/x-mpegurl": Video, "application/dash+xml": Video,
	"application/ogg": Music,
	"application/zip": Compressed, "application/x-zip-compressed": Compressed, "application/x-7z-compressed": Compressed, "application/vnd.rar": Compressed,
	"application/x-rar-compressed": Compressed, "application/gzip": Compressed, "application/x-gzip": Compressed, "application/x-tar": Compressed,
	"application/x-bzip2": Compressed, "application/x-xz": Compressed, "application/zstd": Compressed, "application/x-iso9660-image": Compressed,
	"application/x-msdownload": Programs, "application/x-msi": Programs, "application/vnd.android.package-archive": Programs, "application/java-archive": Programs,
	"application/vnd.microsoft.portable-executable": Programs, "application/x-ms-installer": Programs,
}

// Of is a file's category: what its name's extension says, else the first content type that says
// something (a name without an extension, or with one nobody knows, like "get.php"), else Other.
func Of(name string, contentTypes ...string) string {
	if c, ok := byExtension[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]; ok {
		return c
	}
	for _, contentType := range contentTypes {
		if c := ofType(contentType); c != "" {
			return c
		}
	}
	return Other
}

func ofType(contentType string) string {
	t, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	if c, ok := byType[t]; ok {
		return c
	}
	if strings.HasPrefix(t, "application/vnd.openxmlformats-officedocument.") || strings.HasPrefix(t, "application/vnd.oasis.opendocument.") {
		return Documents
	}
	main, _, _ := strings.Cut(t, "/")
	return map[string]string{"video": Video, "audio": Music, "image": Images}[main]
}
