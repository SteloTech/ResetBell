package resets

import "regexp"

var post = regexp.MustCompile(`(?i)^https://(?:(?:www|mobile)\.)?(?:x|twitter)\.com/(?:[a-z0-9_]+|i/web)/status/(\d+)(?:[/?#].*)?$`)

// PostID normalizes X links across trackers, ignoring handle and tracking parameters.
func PostID(link, fallback string) string {
	if m := post.FindStringSubmatch(link); m != nil {
		return m[1]
	}
	return fallback
}
