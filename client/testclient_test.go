package githubridgeclient

import (
	"context"
	"reflect"
	"testing"

	pb "github.com/brotherlogic/githubridge/proto"
)

func TestAddLabel(t *testing.T) {
	s := GetTestClient()

	s.AddLabel(context.Background(), &pb.AddLabelRequest{
		User:  "user",
		Repo:  "repo",
		Id:    1,
		Label: "donkey",
	})

	labels, err := s.GetLabels(context.Background(), &pb.GetLabelsRequest{
		User: "user",
		Repo: "repo",
		Id:   1,
	})

	if err != nil {
		t.Fatalf("Error getting label: %v", err)
	}

	if len(labels.GetLabels()) != 1 || labels.GetLabels()[0] != "donkey" {
		t.Errorf("Bad labels: %v", labels)
	}
}

func TestCreateIssueAndAddAssignee(t *testing.T) {
	s := GetTestClient()
	ctx := context.Background()

	createResp, err := s.CreateIssue(ctx, &pb.CreateIssueRequest{
		User:      "user",
		Repo:      "repo",
		Title:     "Test Issue",
		Body:      "Body",
		Assignees: []string{"alice"},
	})
	if err != nil {
		t.Fatalf("CreateIssue failed: %v", err)
	}

	issuesResp, err := s.GetIssues(ctx, &pb.GetIssuesRequest{})
	if err != nil {
		t.Fatalf("GetIssues failed: %v", err)
	}
	if len(issuesResp.GetIssues()) != 1 || !reflect.DeepEqual(issuesResp.GetIssues()[0].GetAssignees(), []string{"alice"}) {
		t.Fatalf("expected GetIssues assignees [alice], got %+v", issuesResp.GetIssues())
	}

	issueResp, err := s.GetIssue(ctx, &pb.GetIssueRequest{
		User:   "user",
		Repo:   "repo",
		Id:     int32(createResp.GetIssueId()),
		Caller: "test",
	})
	if err != nil {
		t.Fatalf("GetIssue failed: %v", err)
	}
	if !reflect.DeepEqual(issueResp.GetAssignees(), []string{"alice"}) {
		t.Fatalf("expected GetIssue assignees [alice], got %v", issueResp.GetAssignees())
	}

	_, err = s.AddAssignee(ctx, &pb.AddAssigneeRequest{
		User:     "user",
		Repo:     "repo",
		Id:       int32(createResp.GetIssueId()),
		Assignee: "brotherlogic-automation",
	})
	if err != nil {
		t.Fatalf("AddAssignee failed: %v", err)
	}

	// Adding the same assignee again must not duplicate it.
	_, err = s.AddAssignee(ctx, &pb.AddAssigneeRequest{
		User:     "user",
		Repo:     "repo",
		Id:       int32(createResp.GetIssueId()),
		Assignee: "brotherlogic-automation",
	})
	if err != nil {
		t.Fatalf("duplicate AddAssignee failed: %v", err)
	}

	want := []string{"alice", "brotherlogic-automation"}
	issuesResp, err = s.GetIssues(ctx, &pb.GetIssuesRequest{})
	if err != nil {
		t.Fatalf("GetIssues after AddAssignee failed: %v", err)
	}
	if !reflect.DeepEqual(issuesResp.GetIssues()[0].GetAssignees(), want) {
		t.Fatalf("expected GetIssues assignees %v, got %v", want, issuesResp.GetIssues()[0].GetAssignees())
	}

	issueResp, err = s.GetIssue(ctx, &pb.GetIssueRequest{
		User:   "user",
		Repo:   "repo",
		Id:     int32(createResp.GetIssueId()),
		Caller: "test",
	})
	if err != nil {
		t.Fatalf("GetIssue after AddAssignee failed: %v", err)
	}
	if !reflect.DeepEqual(issueResp.GetAssignees(), want) {
		t.Fatalf("expected GetIssue assignees %v, got %v", want, issueResp.GetAssignees())
	}
}
