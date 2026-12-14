package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	pb "github.com/brotherlogic/githubridge/proto"
)

func TestCreateIssueConcurrentDeduplication(t *testing.T) {
	var createCalls atomic.Int32
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/user/repo/issues" {
			http.Error(w, fmt.Sprintf("unexpected request: %s %s", r.Method, r.URL.Path), http.StatusBadRequest)
			return
		}
		n := createCalls.Add(1)
		time.Sleep(25 * time.Millisecond)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"number": int(n),
			"title":  "Duplicate Title",
			"state":  "open",
		})
	})
	defer ts.Close()

	const workers = 10
	results := make([]*pb.CreateIssueResponse, workers)
	errs := make([]error, workers)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
				User:  "user",
				Repo:  "repo",
				Title: "Duplicate Title",
				Body:  "body",
			})
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d failed: %v", i, err)
		}
	}

	if got := createCalls.Load(); got != 1 {
		t.Fatalf("expected 1 GitHub issue creation call, got %d", got)
	}

	var createdCount, existingCount int
	for i, resp := range results {
		if resp.GetIssueId() != 1 {
			t.Fatalf("goroutine %d expected IssueId 1, got %d", i, resp.GetIssueId())
		}
		if resp.GetAlreadyExistingIssue() {
			existingCount++
		} else {
			createdCount++
		}
	}

	if createdCount != 1 || existingCount != workers-1 {
		t.Fatalf("expected 1 created and %d already existing, got %d created and %d existing",
			workers-1, createdCount, existingCount)
	}

	issuesResp, err := s.GetIssues(context.Background(), &pb.GetIssuesRequest{})
	if err != nil {
		t.Fatalf("GetIssues failed: %v", err)
	}
	if len(issuesResp.GetIssues()) != 1 {
		t.Fatalf("expected 1 cached issue, got %d", len(issuesResp.GetIssues()))
	}
	cached := issuesResp.GetIssues()[0]
	if cached.GetId() != 1 || cached.GetUser() != "user" || cached.GetRepo() != "repo" || cached.GetTitle() != "Duplicate Title" {
		t.Fatalf("unexpected cached issue: %+v", cached)
	}
}

func TestCreateIssueDedupScopedByUserAndRepo(t *testing.T) {
	var createCalls atomic.Int32
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/issues") {
			http.Error(w, fmt.Sprintf("unexpected request: %s %s", r.Method, r.URL.Path), http.StatusBadRequest)
			return
		}
		n := createCalls.Add(1)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"number": int(n),
			"title":  "Shared Title",
			"state":  "open",
		})
	})
	defer ts.Close()

	resp1, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
		User:  "user1",
		Repo:  "repo1",
		Title: "Shared Title",
		Body:  "body",
	})
	if err != nil {
		t.Fatalf("CreateIssue 1 failed: %v", err)
	}
	if resp1.GetAlreadyExistingIssue() || resp1.GetIssueId() != 1 {
		t.Fatalf("expected new issue 1, got %+v", resp1)
	}

	resp2, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
		User:  "user1",
		Repo:  "repo2",
		Title: "Shared Title",
		Body:  "body",
	})
	if err != nil {
		t.Fatalf("CreateIssue 2 failed: %v", err)
	}
	if resp2.GetAlreadyExistingIssue() || resp2.GetIssueId() != 2 {
		t.Fatalf("expected new issue 2 for different repo, got %+v", resp2)
	}

	resp3, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
		User:  "user2",
		Repo:  "repo1",
		Title: "Shared Title",
		Body:  "body",
	})
	if err != nil {
		t.Fatalf("CreateIssue 3 failed: %v", err)
	}
	if resp3.GetAlreadyExistingIssue() || resp3.GetIssueId() != 3 {
		t.Fatalf("expected new issue 3 for different user, got %+v", resp3)
	}

	respDup, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
		User:  "user1",
		Repo:  "repo1",
		Title: "Shared Title",
		Body:  "body",
	})
	if err != nil {
		t.Fatalf("CreateIssue duplicate failed: %v", err)
	}
	if !respDup.GetAlreadyExistingIssue() || respDup.GetIssueId() != 1 {
		t.Fatalf("expected duplicate of issue 1, got %+v", respDup)
	}

	if got := createCalls.Load(); got != 3 {
		t.Fatalf("expected 3 HTTP creation calls, got %d", got)
	}
}

func TestCreateIssueDifferentTitlesRunConcurrently(t *testing.T) {
	var arrived atomic.Int32
	var issueNum atomic.Int32
	var timedOut atomic.Bool
	bothEntered := make(chan struct{})
	var closeOnce sync.Once

	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		if arrived.Add(1) == 2 {
			closeOnce.Do(func() { close(bothEntered) })
		}
		select {
		case <-bothEntered:
		case <-time.After(2 * time.Second):
			timedOut.Store(true)
			http.Error(w, "timed out waiting for concurrent CreateIssue", http.StatusGatewayTimeout)
			return
		}
		n := issueNum.Add(1)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"number": int(n),
			"title":  fmt.Sprintf("Title %d", n),
			"state":  "open",
		})
	})
	defer ts.Close()

	titles := []string{"Title A", "Title B"}
	resps := make([]*pb.CreateIssueResponse, len(titles))
	errs := make([]error, len(titles))

	var wg sync.WaitGroup
	for i, title := range titles {
		wg.Add(1)
		go func(idx int, ttl string) {
			defer wg.Done()
			resps[idx], errs[idx] = s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
				User:  "user",
				Repo:  "repo",
				Title: ttl,
				Body:  "body",
			})
		}(i, title)
	}
	wg.Wait()

	if timedOut.Load() {
		t.Fatal("CreateIssue calls with different titles did not run concurrently")
	}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("CreateIssue %q failed: %v", titles[i], err)
		}
		if resps[i].GetAlreadyExistingIssue() {
			t.Fatalf("CreateIssue %q unexpectedly marked as already existing", titles[i])
		}
	}
}

func TestGetIssuesReturnsSnapshotCopy(t *testing.T) {
	s := &Server{
		issues: []*pb.GithubIssue{
			{
				Id:        1,
				User:      "user",
				Repo:      "repo",
				Title:     "Original",
				State:     pb.IssueState_ISSUE_STATE_OPEN,
				Labels:    []string{"bug"},
				Assignees: []string{"alice"},
			},
		},
	}

	resp1, err := s.GetIssues(context.Background(), &pb.GetIssuesRequest{})
	if err != nil {
		t.Fatalf("GetIssues 1 failed: %v", err)
	}
	if len(resp1.GetIssues()) != 1 {
		t.Fatalf("expected 1 issue, got %d", len(resp1.GetIssues()))
	}

	resp1.Issues[0].Title = "Mutated"
	resp1.Issues[0].Labels[0] = "changed"
	resp1.Issues[0].Assignees[0] = "bob"
	resp1.Issues[0] = nil

	resp2, err := s.GetIssues(context.Background(), &pb.GetIssuesRequest{})
	if err != nil {
		t.Fatalf("GetIssues 2 failed: %v", err)
	}
	if len(resp2.GetIssues()) != 1 || resp2.GetIssues()[0] == nil {
		t.Fatalf("expected 1 non-nil issue, got %+v", resp2.GetIssues())
	}
	got := resp2.GetIssues()[0]
	if got.GetTitle() != "Original" {
		t.Fatalf("expected Title Original, got %q", got.GetTitle())
	}
	if !reflect.DeepEqual(got.GetLabels(), []string{"bug"}) {
		t.Fatalf("expected Labels [bug], got %v", got.GetLabels())
	}
	if !reflect.DeepEqual(got.GetAssignees(), []string{"alice"}) {
		t.Fatalf("expected Assignees [alice], got %v", got.GetAssignees())
	}
}

func TestConcurrentIssuesAccessRace(t *testing.T) {
	var issueSeq atomic.Int32
	s, ts := newTestServerWithHTTP(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/user/repo/issues":
			n := issueSeq.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"number": int(n),
				"title":  fmt.Sprintf("Issue %d", n),
				"state":  "open",
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/assignees"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"number":    1,
				"assignees": []map[string]string{{"login": "alice"}},
			})
		default:
			http.Error(w, fmt.Sprintf("unexpected request: %s %s", r.Method, r.URL.Path), http.StatusBadRequest)
		}
	})
	defer ts.Close()

	sendWebhook := func(payload map[string]interface{}) {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Errorf("failed to marshal webhook payload: %v", err)
			return
		}
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "issues")
		w := httptest.NewRecorder()
		s.githubwebhook(w, req)
	}

	var wg sync.WaitGroup

	// Concurrent CreateIssue callers (overlapping and distinct titles)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				title := fmt.Sprintf("Concurrent Title %d", i%3)
				if _, err := s.CreateIssue(context.Background(), &pb.CreateIssueRequest{
					User:  "user",
					Repo:  "repo",
					Title: title,
					Body:  fmt.Sprintf("body %d-%d", gid, i),
				}); err != nil {
					t.Errorf("CreateIssue failed: %v", err)
				}
			}
		}(g)
	}

	// Concurrent GetIssues + proto.Marshal readers
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				resp, err := s.GetIssues(context.Background(), &pb.GetIssuesRequest{})
				if err != nil {
					t.Errorf("GetIssues failed: %v", err)
					continue
				}
				if _, err := proto.Marshal(resp); err != nil {
					t.Errorf("proto.Marshal failed: %v", err)
				}
				for _, issue := range resp.GetIssues() {
					_ = issue.GetTitle()
					_ = append([]string(nil), issue.GetLabels()...)
					_ = append([]string(nil), issue.GetAssignees()...)
				}
			}
		}()
	}

	// Concurrent webhook handlers
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				num := 100 + gid*10 + i
				sendWebhook(map[string]interface{}{
					"action": "opened",
					"repository": map[string]interface{}{
						"name":  "repo",
						"owner": map[string]interface{}{"login": "user"},
					},
					"issue": map[string]interface{}{
						"number":    num,
						"title":     fmt.Sprintf("Webhook %d", num),
						"assignees": []map[string]string{{"login": "alice"}},
					},
				})
				sendWebhook(map[string]interface{}{
					"action": "labeled",
					"repository": map[string]interface{}{
						"name":  "repo",
						"owner": map[string]interface{}{"login": "user"},
					},
					"issue": map[string]interface{}{"number": 1},
					"label": map[string]interface{}{"name": "seraphine-bug"},
				})
				sendWebhook(map[string]interface{}{
					"action": "assigned",
					"repository": map[string]interface{}{
						"name":  "repo",
						"owner": map[string]interface{}{"login": "user"},
					},
					"assignee": map[string]interface{}{"login": "bob"},
					"issue": map[string]interface{}{
						"number":    1,
						"assignees": []map[string]string{{"login": "alice"}, {"login": "bob"}},
					},
				})
				sendWebhook(map[string]interface{}{
					"action": "unassigned",
					"repository": map[string]interface{}{
						"name":  "repo",
						"owner": map[string]interface{}{"login": "user"},
					},
					"assignee": map[string]interface{}{"login": "bob"},
					"issue": map[string]interface{}{
						"number":    1,
						"assignees": []map[string]string{{"login": "alice"}},
					},
				})
				sendWebhook(map[string]interface{}{
					"action": "closed",
					"repository": map[string]interface{}{
						"name":  "repo",
						"owner": map[string]interface{}{"login": "user"},
					},
					"issue": map[string]interface{}{"number": num},
				})
			}
		}(g)
	}

	// Concurrent AddAssignee callers
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if _, err := s.AddAssignee(context.Background(), &pb.AddAssigneeRequest{
					User:     "user",
					Repo:     "repo",
					Id:       1,
					Assignee: "alice",
				}); err != nil {
					t.Errorf("AddAssignee failed: %v", err)
				}
			}
		}()
	}

	// Concurrent metrics readers
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			s.metrics()
		}
	}()

	wg.Wait()
}
