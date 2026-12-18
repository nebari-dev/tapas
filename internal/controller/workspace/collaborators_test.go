package workspace

import (
	"testing"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/sizes"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
)

// An app with collaborators runs their code: like a preview, it gets
// neither the owner's home nor the owner's shared folders, and adding the
// first collaborator replaces its running pod (its layout changes).
func TestCollaborativeAppRunsWithoutTheOwnersFiles(t *testing.T) {
	t.Parallel()
	ws, tpl := sourceFixtures()
	folder := model.SharedFolder{
		Spec:   model.SharedFolderSpec{Group: "research"},
		Status: model.SharedFolderStatus{ClaimName: "folder-research", GID: 5001, Prepared: true},
	}
	layout := podstorage.Build("alice", podstorage.Input{Folders: []model.SharedFolder{folder}, UID: FixedUID, GID: 100})
	alone := LayoutFingerprint(ws, tpl, layout)

	ws.Collaborators = []string{"bob"}
	pod, err := BuildPod(ws, tpl, "/u/alice/sales-app/", "", layout, sizes.Size{}, testImages)
	if err != nil {
		t.Fatal(err)
	}
	if hasHomeClaim(pod) {
		t.Fatal("an app with collaborators mounts the owner's home or a shared folder")
	}
	if LayoutFingerprint(ws, tpl, layout) == alone {
		t.Fatal("adding a collaborator leaves the running pod in place")
	}
}
