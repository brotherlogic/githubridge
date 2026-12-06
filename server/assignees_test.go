package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/google/go-github/v74/github"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/brotherlogic/githubridge/proto"
)

func newTestServerWithHTTP(t *testing.T, handler http.HandlerFunc) (*Server, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(handler)
	client := github.NewClient(ts.Client())
	u, err := url.Parse(ts.URL + "/")
	if err != nil {
		ts.Close()
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	client.BaseURL = u
	s := &Server{
		client: client,
		user:   "user",
		ready:  true,
	}
	return s, ts
}

func TestCreateIssueWithAssignees(t *testing.T) {
	var receivedBody map[string]interface{}
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/user/repo/issues" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Fatalf("failed to decode request body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"number":    12,
			"title":     "Test Issue",
			"state":     "open",
			"assignees": []map[string]string{{"login": "brotherlogic-automation"}},
		})
	})
	defer ts.Close()

	resp, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
		User:      "user",
		Repo:      "repo",
		Title:     "Test Issue",
		Body:      "Body",
		Assignees: []string{"brotherlogic-automation"},
	})
	if err != nil {
		t.Fatalf("CreateIssue failed: %v", err)
	}
	if resp.GetIssueId() != 12 {
		t.Fatalf("expected issue id 12, got %d", resp.GetIssueId())
	}

	rawAssignees, ok := receivedBody["assignees"].([]interface{})
	if !ok || len(rawAssignees) != 1 || rawAssignees[0] != "brotherlogic-automation" {
		t.Fatalf("expected assignees [brotherlogic-automation] in request body, got %#v", receivedBody["assignees"])
	}

	issuesResp, err := s.GetIssues(context.Background(), &pb.GetIssuesRequest{})
	if err != nil {
		t.Fatalf("GetIssues failed: %v", err)
	}
	if len(issuesResp.GetIssues()) != 1 {
		t.Fatalf("expected 1 cached issue, got %d", len(issuesResp.GetIssues()))
	}
	got := issuesResp.GetIssues()[0].GetAssignees()
	want := []string{"brotherlogic-automation"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected cached assignees %v, got %v", want, got)
	}
}

func TestCreateIssueWithoutAssignees(t *testing.T) {
	var receivedBody map[string]interface{}
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/user/repo/issues" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Fatalf("failed to decode request body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"number": 13,
			"title":  "No Assignee Issue",
			"state":  "open",
		})
	})
	defer ts.Close()

	resp, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
		User:  "user",
		Repo:  "repo",
		Title: "No Assignee Issue",
		Body:  "Body",
	})
	if err != nil {
		t.Fatalf("CreateIssue failed: %v", err)
	}
	if resp.GetIssueId() != 13 {
		t.Fatalf("expected issue id 13, got %d", resp.GetIssueId())
	}
	if _, exists := receivedBody["assignees"]; exists {
		t.Fatalf("expected no assignees key in request body, got %#v", receivedBody["assignees"])
	}
}

func TestAddAssignee(t *testing.T) {
	var calls int
	var receivedBody map[string]interface{}
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/repos/user/repo/issues/42/assignees" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&receivedBody); err != nil {
			t.Fatalf("failed to decode request body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"number":    42,
			"assignees": []map[string]string{{"login": "brotherlogic-automation"}},
		})
	})
	defer ts.Close()

	s.issues = []*pb.GithubIssue{
		{
			Id:    42,
			User:  "user",
			Repo:  "repo",
			State: pb.IssueState_ISSUE_STATE_OPEN,
		},
	}

	_, err := s.AddAssignee(context.Background(), &pb.AddAssigneeRequest{
		User:     "user",
		Repo:     "repo",
		Id:       42,
		Assignee: "brotherlogic-automation",
	})
	if err != nil {
		t.Fatalf("AddAssignee failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", calls)
	}

	rawAssignees, ok := receivedBody["assignees"].([]interface{})
	if !ok || len(rawAssignees) != 1 || rawAssignees[0] != "brotherlogic-automation" {
		t.Fatalf("expected assignees [brotherlogic-automation] in request body, got %#v", receivedBody["assignees"])
	}

	want := []string{"brotherlogic-automation"}
	if !reflect.DeepEqual(s.issues[0].GetAssignees(), want) {
		t.Fatalf("expected cached assignees %v, got %v", want, s.issues[0].GetAssignees())
	}

	// Calling AddAssignee again should not duplicate the assignee in s.issues.
	_, err = s.AddAssignee(context.Background(), &pb.AddAssigneeRequest{
		User:     "user",
		Repo:     "repo",
		Id:       42,
		Assignee: "brotherlogic-automation",
	})
	if err != nil {
		t.Fatalf("second AddAssignee failed: %v", err)
	}
	if !reflect.DeepEqual(s.issues[0].GetAssignees(), want) {
		t.Fatalf("expected cached assignees %v without duplicates, got %v", want, s.issues[0].GetAssignees())
	}
}

func TestAddAssigneeEmptyAssignee(t *testing.T) {
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected HTTP call for empty assignee: %s %s", r.Method, r.URL.Path)
	})
	defer ts.Close()

	_, err := s.AddAssignee(context.Background(), &pb.AddAssigneeRequest{
		User: "user",
		Repo: "repo",
		Id:   42,
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
}

func TestAddAssigneeGitHubError(t *testing.T) {
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Validation Failed"})
	})
	defer ts.Close()

	_, err := s.AddAssignee(context.Background(), &pb.AddAssigneeRequest{
		User:     "user",
		Repo:     "repo",
		Id:       42,
		Assignee: "unknown-user",
	})
	if err == nil {
		t.Fatal("expected error when GitHub returns 422, got nil")
	}
}

func TestGetIssueAssignees(t *testing.T) {
	t.Run("multiple assignees", func(t *testing.T) {
		s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/user/repo/issues/7":
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"number": 7,
					"title":  "Issue 7",
					"state":  "open",
					"assignees": []map[string]string{
						{"login": "alice"},
						{"login": "bob"},
					},
				})
			case "/repos/user/repo/issues/7/sub_issues":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("[]"))
			default:
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
		})
		defer ts.Close()

		resp, err := s.GetIssue(context.Background(), &pb.GetIssueRequest{
			User:   "user",
			Repo:   "repo",
			Id:     7,
			Caller: "test",
		})
		if err != nil {
			t.Fatalf("GetIssue failed: %v", err)
		}
		want := []string{"alice", "bob"}
		if !reflect.DeepEqual(resp.GetAssignees(), want) {
			t.Fatalf("expected assignees %v, got %v", want, resp.GetAssignees())
		}
	})

	t.Run("singular assignee fallback", func(t *testing.T) {
		s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/user/repo/issues/8":
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"number":   8,
					"title":    "Issue 8",
					"state":    "open",
					"assignee": map[string]string{"login": "charlie"},
				})
			case "/repos/user/repo/issues/8/sub_issues":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("[]"))
			default:
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
		})
		defer ts.Close()

		resp, err := s.GetIssue(context.Background(), &pb.GetIssueRequest{
			User:   "user",
			Repo:   "repo",
			Id:     8,
			Caller: "test",
		})
		if err != nil {
			t.Fatalf("GetIssue failed: %v", err)
		}
		want := []string{"charlie"}
		if !reflect.DeepEqual(resp.GetAssignees(), want) {
			t.Fatalf("expected assignees %v, got %v", want, resp.GetAssignees())
		}
	})
}

func TestConvertIssueAssignees(t *testing.T) {
	num := 10
	title := "Converted"
	state := "open"
	alice := "alice"
	bob := "bob"
	charlie := "charlie"

	multi := convertIssue(&github.Issue{
		Number: &num,
		Title:  &title,
		State:  &state,
		Assignees: []*github.User{
			{Login: &alice},
			{Login: &bob},
		},
	}, "repo")
	if !reflect.DeepEqual(multi.GetAssignees(), []string{"alice", "bob"}) {
		t.Fatalf("expected [alice bob], got %v", multi.GetAssignees())
	}

	single := convertIssue(&github.Issue{
		Number:   &num,
		Title:    &title,
		State:    &state,
		Assignee: &github.User{Login: &charlie},
	}, "repo")
	if !reflect.DeepEqual(single.GetAssignees(), []string{"charlie"}) {
		t.Fatalf("expected [charlie], got %v", single.GetAssignees())
	}
}

func TestWebhookAssignees(t *testing.T) {
	s := &Server{}

	sendEvent := func(payload map[string]interface{}) {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("failed to marshal payload: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "issues")
		w := httptest.NewRecorder()
		s.githubwebhook(w, req)
	}

	// Opened with initial assignee
	sendEvent(map[string]interface{}{
		"action": "opened",
		"repository": map[string]interface{}{
			"name":  "repo",
			"owner": map[string]interface{}{"login": "user"},
		},
		"issue": map[string]interface{}{
			"number":    99,
			"title":     "Webhook Issue",
			"assignees": []map[string]string{{"login": "alice"}},
		},
	})
	if len(s.issues) != 1 || !reflect.DeepEqual(s.issues[0].GetAssignees(), []string{"alice"}) {
		t.Fatalf("expected opened issue assignees [alice], got %+v", s.issues)
	}

	// Assigned another user
	sendEvent(map[string]interface{}{
		"action": "assigned",
		"repository": map[string]interface{}{
			"name":  "repo",
			"owner": map[string]interface{}{"login": "user"},
		},
		"assignee": map[string]interface{}{"login": "brotherlogic-automation"},
		"issue": map[string]interface{}{
			"number":    99,
			"assignees": []map[string]string{{"login": "alice"}, {"login": "brotherlogic-automation"}},
		},
	})
	if !reflect.DeepEqual(s.issues[0].GetAssignees(), []string{"alice", "brotherlogic-automation"}) {
		t.Fatalf("expected assigned issue assignees [alice brotherlogic-automation], got %v", s.issues[0].GetAssignees())
	}

	// Unassigned a user
	sendEvent(map[string]interface{}{
		"action": "unassigned",
		"repository": map[string]interface{}{
			"name":  "repo",
			"owner": map[string]interface{}{"login": "user"},
		},
		"assignee": map[string]interface{}{"login": "alice"},
		"issue": map[string]interface{}{
			"number":    99,
			"assignees": []map[string]string{{"login": "brotherlogic-automation"}},
		},
	})
	if !reflect.DeepEqual(s.issues[0].GetAssignees(), []string{"brotherlogic-automation"}) {
		t.Fatalf("expected unassigned issue assignees [brotherlogic-automation], got %v", s.issues[0].GetAssignees())
	}
}
