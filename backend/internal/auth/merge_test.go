package auth

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

const (
	deviceID = "6f1c2d1e-1111-4222-8333-444455556666"
	userID   = "user-1"
)

type fakeSessions struct {
	unmerged map[string][]string // device ID → sessions, oldest first
	created  int
	merged   []string
}

func (f *fakeSessions) CreateAnonymousSession(_ context.Context, sessionUUID, device string) error {
	f.created++
	f.unmerged[device] = append(f.unmerged[device], sessionUUID)
	return nil
}

func (f *fakeSessions) FindUnmergedSessions(_ context.Context, clientID string) ([]string, error) {
	return f.unmerged[clientID], nil
}

func (f *fakeSessions) MergeAnonymousSession(_ context.Context, sessionUUID, _ string) error {
	f.merged = append(f.merged, sessionUUID)
	return nil
}

type fakeGraph struct {
	merged []string
	err    error
}

func (f *fakeGraph) MergeSessionToUser(_ context.Context, sessionUUID, _ string) error {
	if f.err != nil {
		return f.err
	}
	f.merged = append(f.merged, sessionUUID)
	return nil
}

func TestAnonymousSessionSurvivesTokenRenewal(t *testing.T) {
	pg := &fakeSessions{unmerged: map[string][]string{}}
	first, err := anonymousSessionFor(context.Background(), pg, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := anonymousSessionFor(context.Background(), pg, deviceID)
	if err != nil {
		t.Fatal(err)
	}
	if first != second || pg.created != 1 {
		t.Fatalf("renewal gave a new session: %s then %s, %d created", first, second, pg.created)
	}
}

func TestPlaceholderDeviceIDsNeverShareASession(t *testing.T) {
	for _, device := range []string{"unknown", ""} {
		pg := &fakeSessions{unmerged: map[string][]string{device: {"someone-elses-session"}}}
		got, err := anonymousSessionFor(context.Background(), pg, device)
		if err != nil {
			t.Fatal(err)
		}
		if got == "someone-elses-session" {
			t.Fatalf("device ID %q got another client's session", device)
		}
	}
}

func TestMergeMovesEverySessionOfTheDevice(t *testing.T) {
	pg := &fakeSessions{unmerged: map[string][]string{deviceID: {"s1", "s2"}}}
	graph := &fakeGraph{}
	if err := mergeAnonymousSessions(context.Background(), pg, graph, deviceID, userID); err != nil {
		t.Fatal(err)
	}
	want := []string{"s1", "s2"}
	if !reflect.DeepEqual(graph.merged, want) || !reflect.DeepEqual(pg.merged, want) {
		t.Fatalf("graph merged %v, postgres merged %v, want %v", graph.merged, pg.merged, want)
	}
}

func TestMergeRejectsPlaceholderClientID(t *testing.T) {
	pg := &fakeSessions{unmerged: map[string][]string{"unknown": {"someone-elses-session"}}}
	graph := &fakeGraph{}
	if err := mergeAnonymousSessions(context.Background(), pg, graph, "unknown", userID); err == nil {
		t.Fatal("want an error")
	}
	if len(graph.merged)+len(pg.merged) != 0 {
		t.Fatal("merged another client's session")
	}
}

func TestFailedGraphMergeLeavesSessionForNextLogin(t *testing.T) {
	pg := &fakeSessions{unmerged: map[string][]string{deviceID: {"s1"}}}
	if err := mergeAnonymousSessions(context.Background(), pg, &fakeGraph{err: errors.New("down")}, deviceID, userID); err == nil {
		t.Fatal("want an error")
	}
	if len(pg.merged) != 0 {
		t.Fatal("session was marked as merged although its watchlist was not moved")
	}
}
