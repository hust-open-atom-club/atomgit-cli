package api

import (
	"fmt"
	"net/url"
	"strings"
)

// ListUserOrganizations returns at most limit organizations associated with the
// specified user. The AtomGit endpoint requires authentication, and a failure
// on any page discards all partial results.
func ListUserOrganizations(client *Client, username string, limit int) ([]Organization, error) {
	if username == "" || strings.TrimSpace(username) != username {
		return nil, fmt.Errorf("invalid username %q: must not be empty or have surrounding whitespace", username)
	}
	path := "/users/" + url.PathEscape(username) + "/orgs"
	return GetPaginated[Organization](client, limit, func(page, perPage int) string {
		return pageQuery(path, page, perPage)
	})
}
