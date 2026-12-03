package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"testing"
)

func TestListUserOrganizationsPaginatesAndEscapesUsername(t *testing.T) {
	for _, limit := range []int{30, 100, 145} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			calls := 0
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.URL.EscapedPath() != "/users/alice%25dev/orgs" {
					t.Fatalf("request = %s %s", r.Method, r.URL.EscapedPath())
				}
				if got := r.URL.Query().Get("page"); got != strconv.Itoa(calls) {
					t.Fatalf("page = %q, want %d", got, calls)
				}
				if got := r.URL.Query().Get("per_page"); got != "100" {
					t.Fatalf("per_page = %q, want 100", got)
				}

				count := 100
				if calls == 2 {
					count = 45
				}
				organizations := make([]Organization, count)
				for index := range organizations {
					organizations[index].Path = fmt.Sprintf("org-%d", (calls-1)*100+index)
				}
				_ = json.NewEncoder(w).Encode(organizations)
			})

			organizations, err := ListUserOrganizations(client, "alice%dev", limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(organizations) != min(limit, 145) {
				t.Fatalf("len = %d, want %d", len(organizations), min(limit, 145))
			}
			if organizations[0].Path != "org-0" {
				t.Fatalf("first organization = %q", organizations[0].Path)
			}
			wantCalls := 1
			if limit > 100 {
				wantCalls = 2
			}
			if calls != wantCalls {
				t.Fatalf("calls = %d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestListUserOrganizationsRejectsInvalidUsernameBeforeRequest(t *testing.T) {
	for _, username := range []string{"", "   ", " alice", "alice ", " alice "} {
		t.Run(strconv.Quote(username), func(t *testing.T) {
			client := newTestClient(t, func(http.ResponseWriter, *http.Request) {
				t.Fatal("request made for an empty username")
			})
			organizations, err := ListUserOrganizations(client, username, 30)
			if err == nil || organizations != nil {
				t.Fatalf("organizations = %#v, error = %v", organizations, err)
			}
		})
	}
}

func TestListUserOrganizationsDiscardsPartialResults(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(make([]Organization, 100))
	})

	organizations, err := ListUserOrganizations(client, "alice", 101)
	if err == nil || organizations != nil {
		t.Fatalf("organizations = %#v, error = %v", organizations, err)
	}
	if !IsHTTPStatus(err, http.StatusForbidden) {
		t.Fatalf("error lost HTTP status: %v", err)
	}
}

func TestListUserOrganizationsResponseContract(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
		want   []Organization
	}{
		{name: "empty", body: `[]`, status: http.StatusOK, want: []Organization{}},
		{name: "field mapping", body: `[{"id":7,"path":"team","name":"Team","description":"Description","html_url":"https://example.test/team","public":true}]`, status: http.StatusOK, want: []Organization{{ID: 7, Path: "team", Name: "Team", Description: "Description", HTMLURL: "https://example.test/team", Public: true}}},
		{name: "object", body: `{}`, status: http.StatusOK},
		{name: "malformed", body: `[`, status: http.StatusOK},
		{name: "created", body: `[]`, status: http.StatusCreated, want: []Organization{}},
		{name: "forbidden", body: `{}`, status: http.StatusForbidden},
		{name: "not found", body: `{}`, status: http.StatusNotFound},
		{name: "server error", body: `{}`, status: http.StatusInternalServerError},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			})
			organizations, err := ListUserOrganizations(client, "alice", 30)
			if test.want == nil {
				if err == nil || organizations != nil {
					t.Fatalf("organizations = %#v, error = %v", organizations, err)
				}
				if test.status != http.StatusOK && !IsHTTPStatus(err, test.status) {
					t.Fatalf("lost HTTP status %d: %v", test.status, err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(organizations, test.want) {
				t.Fatalf("organizations = %#v, want %#v, error = %v", organizations, test.want, err)
			}
		})
	}
}
