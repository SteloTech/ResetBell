package bot

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"github.com/SteloTech/ResetBell/internal/resets"
	"time"
)

type source struct{ product, site, endpoint, page string }

func sources(p string) []source {
	root := "https://reset-tracker.com/" + p + "/"
	list := []source{{p, "Reset Tracker", root + "feed.xml", root}}
	if p == "antigravity" {
		return append(list, source{p, "Antigravity Resets", "https://antigravity-resets.com/api/v1/resets", "https://antigravity-resets.com/"})
	}
	return append(list, source{p, "Retro AI Tracker", "https://retroaitracker.com/api/public/resets/" + p, "https://retroaitracker.com/" + p + "-resets"})
}

type event struct {
	At                            time.Time
	Kind, Link, Scope, Site, Page string
	Seen                          map[string]time.Time
}

func (e event) key() string {
	id := resets.PostID(e.Link, "")
	if id == "" {
		return ""
	}
	phase := "reset:"
	if e.Kind == "预告" {
		phase = "sched:"
	}
	return phase + id
}
func (s source) read(ctx context.Context) ([]event, error) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", s.endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return s.parse(io.LimitReader(resp.Body, 4<<20))
}
func (s source) parse(r io.Reader) ([]event, error) {
	var out []event
	add := func(at time.Time, kind, link, scope string) {
		e := event{At: at, Kind: kind, Link: link, Scope: scope, Site: s.site, Page: s.page}
		if !at.IsZero() && e.key() != "" && kind != "" {
			out = append(out, e)
		}
	}
	switch s.site {
	case "Reset Tracker":
		var rss struct {
			Items []struct {
				GUID string `xml:"guid"`
				Date string `xml:"pubDate"`
			} `xml:"channel>item"`
		}
		if err := xml.NewDecoder(r).Decode(&rss); err != nil {
			return nil, err
		}
		for _, i := range rss.Items {
			parts := strings.SplitN(i.GUID, ":", 4)
			if len(parts) != 4 || parts[0] != s.product {
				continue
			}
			at, _ := http.ParseTime(i.Date)
			if at.IsZero() {
				at, _ = time.Parse(time.RFC1123Z, i.Date)
			}
			add(at, map[string]string{"reset": "已重置", "banked": "可领取重置机会"}[parts[1]], parts[3], "")
		}
	case "Retro AI Tracker":
		var v struct {
			Provider string
			Entries  []struct {
				At, Label, Scope, Source string
				DayOnly                  bool
			}
		}
		if err := json.NewDecoder(r).Decode(&v); err != nil {
			return nil, err
		}
		if v.Provider != s.product {
			return nil, fmt.Errorf("unexpected provider")
		}
		for _, i := range v.Entries {
			if i.DayOnly {
				continue
			}
			at, _ := time.Parse(time.RFC3339, i.At)
			add(at, map[string]string{"Completed": "已重置", "Announced": "预告", "Banked reset": "可领取重置机会"}[i.Label], i.Source, i.Scope)
		}
	case "Antigravity Resets":
		var v struct {
			Resets []struct {
				Timestamp time.Time
				URL, Type string
				Models    []string
			}
		}
		if err := json.NewDecoder(r).Decode(&v); err != nil {
			return nil, err
		}
		for _, i := range v.Resets {
			if i.Type == "regular" {
				add(i.Timestamp, "已重置", i.URL, strings.Join(i.Models, "、"))
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有可识别的重置公告")
	}
	return out, nil
}
