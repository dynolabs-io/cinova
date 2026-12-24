package workflow

import (
	"context"
	"reflect"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/dynolabs-io/cinova/backend/internal/chat"
	"github.com/dynolabs-io/cinova/backend/internal/graph"
)

func TestTheWorkflowAsksWithCheckedFilters(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	step := func(name string, does any) {
		env.RegisterActivityWithOptions(does, activity.RegisterOptions{Name: name})
	}

	var asked graph.ChatFilters
	step("ExtractIntentActivity", func(context.Context, chat.ExtractIntentInput) (*chat.ExtractIntentOutput, error) {
		return &chat.ExtractIntentOutput{Genres: []string{"crime"}, Themes: []string{""}, Directors: []string{""}, MaxYear: 95}, nil
	})
	step("FetchCandidatesActivity", func(_ context.Context, in chat.FetchCandidatesInput) (*chat.FetchCandidatesOutput, error) {
		asked = in.Filters
		return &chat.FetchCandidatesOutput{}, nil
	})
	step("WriteRecsActivity", func(context.Context, chat.WriteRecsInput) (*chat.WriteRecsOutput, error) {
		return &chat.WriteRecsOutput{Reply: "Hi"}, nil
	})
	env.ExecuteWorkflow(ChatWorkflow, ChatInput{Message: "crime films until 95"})

	var out ChatOutput
	if err := env.GetWorkflowResult(&out); err != nil || out.Reply != "Hi" {
		t.Fatalf("%+v, %v", out, err)
	}
	if want := (graph.ChatFilters{Genres: []string{"Crime"}, MaxYear: 1995, MinScore: 40}); !reflect.DeepEqual(asked, want) {
		t.Errorf("asked for %+v, want %+v", asked, want)
	}
}
