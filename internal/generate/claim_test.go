package generate_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/zoldecklabs/cooktuff/internal/generate"
)

func claimNothing(generate.Item) bool { return false }

// The manifest is a file in the repository, so what it says cooktuff wrote is
// not proof. Each case first records something in the manifest, which stands
// for a manifest someone forged, and then syncs a different desired output.
func TestSyncNeedsAClaimToChangeTrackedContent(t *testing.T) {
	whole := func(path string, op generate.Op, reason string) generate.Action {
		return generate.Action{Path: path, Op: op, Reason: reason}
	}
	onlyOurLink := func(item generate.Item) bool {
		return item.Kind == generate.KindSymlink && item.Path == "skills" && item.Target == "../ours"
	}
	byPath := func(path string) func(generate.Item) bool {
		return func(item generate.Item) bool { return item.Path == path }
	}

	tests := []struct {
		name string
		// recorded is synced first, with every claim, to fill the manifest.
		recorded generate.Output
		desired  generate.Output
		claims   func(generate.Item) bool
		want     generate.Action
		// again is the action of the next run.
		again generate.Action
		// path and wantDisk say what is on disk after the run.
		path, wantDisk string
		// wantTracked says whether the manifest still holds the item.
		wantTracked bool
	}{
		{
			name:     "file that no adapter claims",
			recorded: file("a.md", "mine"), desired: file("a.md", "new"), claims: claimNothing,
			want:  whole("a.md", generate.OpConflict, reasonNoClaim),
			again: whole("a.md", generate.OpConflict, reasonForeign),
			path:  "a.md", wantDisk: "file:mine",
		},
		{
			name:     "file with no claims at all",
			recorded: file("a.md", "mine"), desired: file("a.md", "new"), claims: nil,
			want:  whole("a.md", generate.OpConflict, reasonNoClaim),
			again: whole("a.md", generate.OpConflict, reasonForeign),
			path:  "a.md", wantDisk: "file:mine",
		},
		{
			name:     "file claimed by its path",
			recorded: file("a.md", "old"), desired: file("a.md", "new"), claims: byPath("a.md"),
			want:  whole("a.md", generate.OpUpdate, ""),
			again: whole("a.md", generate.OpUnchanged, ""),
			path:  "a.md", wantDisk: "file:new", wantTracked: true,
		},
		{
			name:     "link to a target that no adapter generates",
			recorded: generate.Symlink("skills", "../mine"), desired: generate.Symlink("skills", "../ours"), claims: onlyOurLink,
			want:  whole("skills", generate.OpConflict, reasonNoClaim),
			again: whole("skills", generate.OpConflict, reasonForeign),
			path:  "skills", wantDisk: "symlink:../mine",
		},
		{
			name:     "link that an adapter generated with another target",
			recorded: generate.Symlink("skills", "../ours"), desired: generate.Symlink("skills", "../ours-v2"), claims: onlyOurLink,
			want:  whole("skills", generate.OpUpdate, ""),
			again: whole("skills", generate.OpUnchanged, ""),
			path:  "skills", wantDisk: "symlink:../ours-v2", wantTracked: true,
		},
		{
			name:     "member that no adapter claims",
			recorded: shared(member(`"mine"`, "a")), desired: shared(member(`"new"`, "a")), claims: claimNothing,
			want:  part("/a", generate.OpConflict, reasonNoClaim),
			again: part("/a", generate.OpConflict, reasonForeign),
			path:  settings, wantDisk: "file:{\n  \"a\": \"mine\"\n}\n",
		},
		{
			name:     "member that an adapter claims",
			recorded: shared(member(`"old"`, "a")), desired: shared(member(`"new"`, "a")), claims: claimAll,
			want:  part("/a", generate.OpUpdate, ""),
			again: part("/a", generate.OpUnchanged, ""),
			path:  settings, wantDisk: "file:{\n  \"a\": \"new\"\n}\n", wantTracked: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			mustSync(t, root, []generate.Output{tt.recorded})
			outputs := []generate.Output{tt.desired}
			before := snapshot(t, root)

			predicted, err := generate.Sync(root, outputs, tt.claims, true)
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			if after := snapshot(t, root); !reflect.DeepEqual(after, before) {
				t.Errorf("the dry run changed the project: %v, was %v", after, before)
			}
			got, err := generate.Sync(root, outputs, tt.claims, false)
			if err != nil {
				t.Fatalf("Sync: %v", err)
			}
			if want := []generate.Action{tt.want}; !reflect.DeepEqual(got, want) || !reflect.DeepEqual(predicted, want) {
				t.Errorf("actions = %+v, dry run = %+v; want both %+v", got, predicted, want)
			}
			if on := disk(t, root, tt.path); on != tt.wantDisk {
				t.Errorf("%s = %q, want %q", tt.path, on, tt.wantDisk)
			}
			if isTracked := len(tracked(t, root))+len(trackedParts(t, root)) > 0; isTracked != tt.wantTracked {
				t.Errorf("tracked = %v, want %v", isTracked, tt.wantTracked)
			}

			again, err := generate.Sync(root, outputs, tt.claims, false)
			if err != nil {
				t.Fatalf("second Sync: %v", err)
			}
			if want := []generate.Action{tt.again}; !reflect.DeepEqual(again, want) {
				t.Errorf("second run: actions = %+v, want %+v", again, want)
			}
			if on := disk(t, root, tt.path); on != tt.wantDisk {
				t.Errorf("second run: %s = %q, want %q", tt.path, on, tt.wantDisk)
			}
		})
	}
}

// The claim is asked about what is on disk now, not about what is wanted.
func TestSyncAsksTheClaimAboutTheDisk(t *testing.T) {
	root := t.TempDir()
	mustSync(t, root, []generate.Output{generate.Symlink("skills", "../old"), shared(member(`"old"`, "a"))})
	var asked []string
	claims := func(item generate.Item) bool {
		asked = append(asked, fmt.Sprintf("%s %s target=%q keys=%v element=%v value=%s", item.Path, item.Kind, item.Target, item.Keys, item.Element, item.Value))
		return true
	}

	outputs := []generate.Output{generate.Symlink("skills", "../new"), shared(member(`"new"`, "a"))}
	if _, err := generate.Sync(root, outputs, claims, false); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	want := []string{
		`skills symlink target="../old" keys=[] element=false value=`,
		settings + ` shared-json target="" keys=[a] element=false value="old"`,
	}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("claims was asked about %+v, want %+v", asked, want)
	}
}

// Nothing changes on disk, so nothing needs a claim.
func TestSyncNeedsNoClaimForWhatIsInPlace(t *testing.T) {
	root := t.TempDir()
	outputs := []generate.Output{file("a.md", "one"), generate.Symlink("skills", "../ours"), shared(member(`1`, "a"), element(`"x"`, "list"))}
	mustSync(t, root, outputs)

	got, err := generate.Sync(root, outputs, nil, false)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	for _, a := range got {
		if a.Op != generate.OpUnchanged {
			t.Errorf("action = %+v, want unchanged", a)
		}
	}
	if len(tracked(t, root)) != 2 || len(trackedParts(t, root)) != 2 {
		t.Errorf("tracked = %v and %v, want everything still tracked", tracked(t, root), trackedParts(t, root))
	}
}
