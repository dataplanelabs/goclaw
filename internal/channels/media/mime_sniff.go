package media

import (
	"archive/zip"
	"net/http"
	"os"
	"strings"
)

const octetStream = "application/octet-stream"

const (
	mimeDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimePPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
)

// SniffMIMEType reports a file's type from its leading bytes, for files whose name says nothing
// (a CDN token path saved as .bin). It tells Office files from plain zips. Returns
// application/octet-stream when the content is not recognised and "" when the file cannot be read.
func SniffMIMEType(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	f.Close()

	ct := http.DetectContentType(buf[:n])
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if ct == "application/zip" {
		return officeZipMIME(path)
	}
	return ct
}

func officeZipMIME(path string) string {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "application/zip"
	}
	defer zr.Close()
	for _, f := range zr.File {
		switch {
		case strings.HasPrefix(f.Name, "word/"):
			return mimeDOCX
		case strings.HasPrefix(f.Name, "xl/"):
			return mimeXLSX
		case strings.HasPrefix(f.Name, "ppt/"):
			return mimePPTX
		}
	}
	return "application/zip"
}

// DetectFileMIMEType is DetectMIMEType for a file on disk: the extension decides when it names a
// known type, and the content decides when it does not.
func DetectFileMIMEType(path string) string {
	if m := DetectMIMEType(path); m != octetStream {
		return m
	}
	if m := SniffMIMEType(path); m != "" {
		return m
	}
	return octetStream
}

// ExtForSniffedMIME returns the file extension for a type SniffMIMEType can return, or "".
func ExtForSniffedMIME(mimeType string) string {
	switch mimeType {
	case "application/pdf":
		return ".pdf"
	case mimeDOCX:
		return ".docx"
	case mimeXLSX:
		return ".xlsx"
	case mimePPTX:
		return ".pptx"
	case "application/zip":
		return ".zip"
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	case "video/mp4":
		return ".mp4"
	case "audio/mpeg":
		return ".mp3"
	case "audio/ogg":
		return ".ogg"
	case "text/plain":
		return ".txt"
	}
	return ""
}
