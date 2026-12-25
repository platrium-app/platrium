package workspace

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"platrium/internal/apperr"
)

// What an office server that speaks WOPI opens is in its discovery document. Microsoft
// describes it: https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/online/discovery

const (
	discoveryPath    = "/hosting/discovery"
	discoveryTimeout = 5 * time.Second
	maxDiscovery     = 2 << 20
	maxFileTypes     = 2000
	maxRedirects     = 3
)

// The administrator who typed the address sees these, and nothing of what it answered. The
// reason is in the log.
var (
	errNoAnswer = fmt.Errorf("%w: nothing answers at this address. Platrium's server has to reach it", apperr.ErrInvalid)
	errNoOffice = fmt.Errorf("%w: what answers at this address isn't an office server that speaks WOPI", apperr.ErrInvalid)
)

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: discoveryTimeout,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// readFileTypes asks an office server what it opens.
func (w *Workspace) readFileTypes(ctx context.Context, address string) ([]FileType, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+discoveryPath, nil)
	if err != nil {
		return nil, errNoAnswer
	}
	resp, err := w.http.Do(req)
	if err != nil {
		log.Printf("failed to read WOPI discovery: %v", err)
		return nil, errNoAnswer
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("failed to read WOPI discovery from %s: status %d", address, resp.StatusCode)
		return nil, errNoOffice
	}
	types, err := parseDiscovery(io.LimitReader(resp.Body, maxDiscovery))
	if err != nil {
		log.Printf("failed to read WOPI discovery from %s: %v", address, err)
		return nil, errNoOffice
	}
	return types, nil
}

type discovery struct {
	XMLName xml.Name `xml:"wopi-discovery"`
	Zones   []struct {
		Name string `xml:"name,attr"`
		Apps []struct {
			Actions []struct {
				Name      string `xml:"name,attr"`
				Extension string `xml:"ext,attr"`
				Requires  string `xml:"requires,attr"`
				Link      string `xml:"urlsrc,attr"`
			} `xml:"action"`
		} `xml:"app"`
	} `xml:"net-zone"`
}

// zones are the addresses that a server can have, the best one for a browser first.
var zones = []string{"external-https", "external-http", "internal-https", "internal-http"}

// parseDiscovery returns what an office server views and edits. It leaves out what needs more
// than Conduit can do.
func parseDiscovery(r io.Reader) ([]FileType, error) {
	var d discovery
	if err := xml.NewDecoder(r).Decode(&d); err != nil {
		return nil, err
	}
	for _, name := range zones {
		var out []FileType
		seen := map[string]bool{}
		for _, zone := range d.Zones {
			if zone.Name != name {
				continue
			}
			for _, app := range zone.Apps {
				for _, a := range app.Actions {
					edit := a.Name == "edit"
					ext := strings.ToLower(strings.TrimPrefix(a.Extension, "."))
					key := a.Name + " " + ext
					if (!edit && a.Name != "view") || ext == "" || seen[key] || !conduitCan(a.Requires) || !isLink(a.Link) {
						continue
					}
					seen[key] = true
					out = append(out, FileType{Extension: ext, Edit: edit, Link: a.Link})
				}
			}
		}
		if len(out) > maxFileTypes {
			return nil, errors.New("too many file types")
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, errors.New("it opens no files")
}

func conduitCan(requires string) bool {
	return !slices.ContainsFunc(strings.Split(requires, ","), func(need string) bool {
		need = strings.TrimSpace(need)
		return need != "" && need != "locks" && need != "update"
	})
}

func isLink(raw string) bool {
	u, err := url.Parse(placeholder.ReplaceAllString(raw, ""))
	return err == nil && len(raw) <= maxURLLen && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// placeholder is something in a link that a host can fill in, such as <ui=UI_LLCC&>. What it
// doesn't know, it leaves out.
var placeholder = regexp.MustCompile(`<([^<>=]*)=([^<>&]*)(&?)>`)

// linkFor makes the link that opens a file.
func (w *Workspace) linkFor(link, fileID string) string {
	source := url.QueryEscape(w.conduit.JoinPath("wopi", "files", fileID).String())
	filled := false
	link = placeholder.ReplaceAllStringFunc(link, func(p string) string {
		m := placeholder.FindStringSubmatch(p)
		if m[2] != "WOPI_SOURCE" {
			return ""
		}
		filled = true
		return m[1] + "=" + source + m[3]
	})
	if filled {
		return link
	}
	switch {
	case !strings.Contains(link, "?"):
		link += "?"
	case !strings.HasSuffix(link, "?") && !strings.HasSuffix(link, "&"):
		link += "&"
	}
	return link + "WOPISrc=" + source
}
