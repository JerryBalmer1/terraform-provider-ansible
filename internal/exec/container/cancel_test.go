package container

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/exec"
)

type fakeEngine struct {
	items     []container.Summary
	listOpts  client.ContainerListOptions
	stopErr   error
	removeErr error
	stopped   []string
	removed   []string
}

func (f *fakeEngine) ContainerList(_ context.Context, o client.ContainerListOptions) (client.ContainerListResult, error) {
	f.listOpts = o
	return client.ContainerListResult{Items: f.items}, nil
}

func (f *fakeEngine) ContainerStop(_ context.Context, id string, _ client.ContainerStopOptions) (client.ContainerStopResult, error) {
	f.stopped = append(f.stopped, id)
	return client.ContainerStopResult{}, f.stopErr
}

func (f *fakeEngine) ContainerRemove(_ context.Context, id string, o client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	if !o.Force {
		return client.ContainerRemoveResult{}, errors.New("remove without force")
	}
	f.removed = append(f.removed, id)
	return client.ContainerRemoveResult{}, f.removeErr
}

func TestCancelByLabel(t *testing.T) {
	notFound := cerrdefs.ErrNotFound
	tests := []struct {
		name      string
		items     []string
		stopErr   error
		removeErr error
		wantErr   bool
	}{
		{name: "nothing matches", items: nil},
		{name: "stops and removes each match", items: []string{"a", "b"}},
		{name: "already gone is not an error", items: []string{"a"}, stopErr: notFound, removeErr: notFound},
		{name: "removal in progress is not an error", items: []string{"a"}, removeErr: cerrdefs.ErrConflict},
		{name: "engine failure is reported", items: []string{"a"}, removeErr: errors.New("boom"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeEngine{stopErr: tt.stopErr, removeErr: tt.removeErr}
			for _, id := range tt.items {
				f.items = append(f.items, container.Summary{ID: id})
			}
			err := cancelByLabel(context.Background(), f, "root-1")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !f.listOpts.All {
				t.Error("list must include stopped containers")
			}
			labels := f.listOpts.Filters["label"]
			if !labels[Label] || !labels[exec.LabelRootRunID+"=root-1"] || len(labels) != 2 {
				t.Errorf("label filter = %v", labels)
			}
			if !slices.Equal(f.stopped, tt.items) || !slices.Equal(f.removed, tt.items) {
				t.Errorf("stopped %v removed %v, want %v", f.stopped, f.removed, tt.items)
			}
		})
	}
}

func TestCancelEmptyRootIsNoop(t *testing.T) {
	// Must not even need an engine.
	if err := (&Target{EngineHost: "tcp://127.0.0.1:1"}).Cancel(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
}

// TestDockerCancel starts a long-running labelled worker and cancels it by
// root run id from a second Target value.
func TestDockerCancel(t *testing.T) {
	needDocker(t)
	root := "cancel-test-" + time.Now().Format("150405.000000")
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan error, 1)
	go func() {
		_, err := (&Target{}).Run(context.Background(), pr, &bytes.Buffer{}, exec.RunOpts{
			Image:  testImage(),
			Args:   []string{"sleep", "60"},
			Labels: exec.Lineage{RunID: root, RootRunID: root}.Labels(),
		})
		done <- err
	}()
	deadline := time.Now().Add(30 * time.Second)
	for len(workerContainers(t)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("worker container never appeared")
		}
		time.Sleep(200 * time.Millisecond)
	}
	tgt := &Target{}
	if err := tgt.Cancel(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Logf("Run after Cancel: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after Cancel")
	}
	if err := tgt.Cancel(context.Background(), root); err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
	assertNoLeftovers(t)
}
