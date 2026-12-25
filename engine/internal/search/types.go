package search

import "strings"

// Type is a kind of file, or a folder.
type Type string

const (
	Folder       Type = "FOLDER"
	Document     Type = "DOCUMENT"
	Spreadsheet  Type = "SPREADSHEET"
	Presentation Type = "PRESENTATION"
	PDF          Type = "PDF"
	Image        Type = "IMAGE"
	Video        Type = "VIDEO"
	Audio        Type = "AUDIO"
)

// fileType has the patterns that a file's MIME type or, if that says nothing, its name
// must fit.
type fileType struct{ mime, names []string }

const (
	ooxml = "application/vnd.openxmlformats-officedocument."
	odf   = "application/vnd.oasis.opendocument."
)

var fileTypes = map[Type]fileType{
	Document: {
		mime:  []string{"application/msword%", ooxml + "wordprocessingml%", odf + "text%", "application/rtf%", "text/rtf%", "text/plain%", "text/markdown%", "application/vnd.apple.pages%"},
		names: extensions("doc docx docm odt rtf txt md pages"),
	},
	Spreadsheet: {
		mime:  []string{"application/vnd.ms-excel%", ooxml + "spreadsheetml%", odf + "spreadsheet%", "text/csv%", "text/tab-separated-values%", "application/vnd.apple.numbers%"},
		names: extensions("xls xlsx xlsm ods csv tsv numbers"),
	},
	Presentation: {
		mime:  []string{"application/vnd.ms-powerpoint%", ooxml + "presentationml%", odf + "presentation%", "application/vnd.apple.keynote%"},
		names: extensions("ppt pptx pptm odp key"),
	},
	PDF:   {mime: []string{"application/pdf%"}, names: extensions("pdf")},
	Image: {mime: []string{"image/%"}, names: extensions("jpg jpeg png gif webp avif heic heif bmp tif tiff svg")},
	Video: {mime: []string{"video/%"}, names: extensions("mp4 m4v mov mkv webm avi")},
	Audio: {mime: []string{"audio/%"}, names: extensions("mp3 m4a aac wav flac ogg opus aiff")},
}

func extensions(list string) []string {
	out := strings.Fields(list)
	for i, ext := range out {
		out[i] = "%." + ext
	}
	return out
}
