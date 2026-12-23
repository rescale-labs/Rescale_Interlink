package api

import (
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	"strings"

	"github.com/rescale/rescale-int/internal/constants"
)

// listPageSize is the largest page the platform's file, core type and project
// listings serve, and its software listing serves one as large. Their default
// pages are far smaller, and every page is a request against the rate limit, so
// a listing that may read many pages asks for this one.
const listPageSize = 1000

// listAll lists every result that passes the filters ("name=value"), pageSize a
// page, or returns nothing but the error that ended the listing: a partial list
// would pass for a complete one.
func listAll[T any](ctx context.Context, c *Client, what, path string, pageSize int, filters ...string) ([]T, error) {
	path = fmt.Sprintf("%s?page_size=%d", path, pageSize)
	for _, filter := range filters {
		path += "&" + filter
	}
	var all []T
	err := listPages(ctx, c, what, path, func(result T) bool {
		all = append(all, result)
		return true
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

// listPages GETs path and then each page's next link, passing every result to
// keep until keep returns false or a page is empty or names no next one. The
// platform numbers its pages over an ordered list, so nothing follows an empty
// page, whatever its count promised, and a next link already followed can only
// lead round a loop: that ends the listing with an error. So does the page
// cap, which counts every page read. Both errors say how many results had been
// listed.
func listPages[T any](ctx context.Context, c *Client, what, path string, keep func(T) bool) error {
	followed := make(map[string]bool)
	listed := 0
	for pages := 0; path != ""; pages++ {
		switch {
		case followed[path]:
			return fmt.Errorf("%s listing stopped: the server repeated a page link (%d listed)", what, listed)
		case pages == constants.MaxPaginationPages:
			return fmt.Errorf("%s listing incomplete after %d pages (%d listed)", what, pages, listed)
		case pages == constants.PaginationWarningThreshold:
			notifyUser(fmt.Sprintf("Warning: %s listing has read %d of at most %d pages (%d listed so far)",
				what, pages, constants.MaxPaginationPages, listed))
		}
		followed[path] = true

		resp, err := c.doRequest(ctx, "GET", path, nil)
		if err != nil {
			return err
		}
		if resp.StatusCode != nethttp.StatusOK {
			body := readResponseBody(resp.Body)
			resp.Body.Close()
			return fmt.Errorf("list %s failed: status %d: %s", what, resp.StatusCode, body)
		}
		var page struct {
			Next    *string `json:"next"`
			Results []T     `json:"results"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("failed to decode %s response: %w", what, err)
		}
		if len(page.Results) == 0 {
			return nil
		}

		for _, result := range page.Results {
			listed++
			if !keep(result) {
				return nil
			}
		}
		path = ""
		if page.Next != nil {
			path = extractAPIPath(*page.Next)
		}
	}
	return nil
}

// extractAPIPath extracts the API path from a full URL or returns the path as-is.
//
// Use this — not TrimPrefix against c.baseURL — to turn a paginated "next" link
// into a request path. Platform URLs are validated case-insensitively, so a
// configured host of "Platform.Rescale.com" never matches the canonical host the
// API echoes back, and the untrimmed URL would be concatenated onto the base
// into a host-in-path address that fails DNS on every retry.
func extractAPIPath(url string) string {
	if strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "http://") {
		if idx := strings.Index(url, "/api/"); idx >= 0 {
			return url[idx:]
		}
	}
	return url
}
