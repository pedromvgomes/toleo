package forgetest

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
)

func TestFakeWithDraftsPassesTheContract(t *testing.T) {
	Run(t, func(testing.TB) forge.Forge { return NewFake() })
}

func TestFakeWithoutDraftsPassesTheContract(t *testing.T) {
	Run(t, func(testing.TB) forge.Forge { return NewFake(WithoutDrafts()) })
}

// shown is a forge without drafts that still shows a staged release, not final, to
// FindRelease.
type shown struct{ *Fake }

func (shown) Capabilities() forge.Capabilities { return forge.Capabilities{} }

func TestAForgeWithoutDraftsMayShowAStagedReleaseNotFinal(t *testing.T) {
	Run(t, func(testing.TB) forge.Forge { return shown{NewFake()} })
}

func TestAForgeThatCannotSetHeadsIsHeldToTheUnknownPullRequestOnly(t *testing.T) {
	// The embedded interface hides the Fake's SetHead.
	type plain struct{ forge.Forge }
	Run(t, func(testing.TB) forge.Forge { return plain{NewFake()} })
}

func TestTheSuiteReportsAMergeThatLeavesThePullRequestOpen(t *testing.T) {
	got := failures(func(testing.TB) forge.Forge {
		return newFlawed(NewFake(), false, func(op, key string, _ int, res any, err *error) {
			if op == "FindOpenPR" && key == "merge-me>main" {
				*res.(**forge.PR) = &forge.PR{Number: 1}
			}
		})
	})
	if !slices.ContainsFunc(got, func(f string) bool { return strings.Contains(f, "FindOpenPR after MergePR") }) {
		t.Fatalf("failures = %q, want FindOpenPR after MergePR reported", got)
	}
}

// recorder is a testing.TB that records failures instead of failing the test that runs
// the suite.
type recorder struct {
	testing.TB
	failures []string
	helpers  map[string]bool
}

// Helper records the name of the function that called it.
func (r *recorder) Helper() {
	pc, _, _, _ := runtime.Caller(1)
	name := runtime.FuncForPC(pc).Name()
	if r.helpers == nil {
		r.helpers = map[string]bool{}
	}
	r.helpers[name[strings.LastIndex(name, ".")+1:]] = true
}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// record runs the suite on newForge and returns the recorder that watched it.
func record(newForge func(testing.TB) forge.Forge) *recorder {
	r := &recorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				r.failures = append(r.failures, fmt.Sprintf("panic: %v", p))
			}
		}()
		Run(r, newForge)
	}()
	<-done
	return r
}

// failures runs the suite on newForge and returns what it reported.
func failures(newForge func(testing.TB) forge.Forge) []string {
	return record(newForge).failures
}

func TestEveryHelperOfTheSuiteMarksItself(t *testing.T) {
	r := record(func(testing.TB) forge.Forge { return NewFake() })
	for _, name := range []string{
		"Run", "expect", "need", "pullRequests", "mergePullRequest", "unknownRelease", "stageAttachFinalize",
		"attachReplaces", "publishInOneStep", "existingRelease", "unknownReleaseSteps", "latestRelease",
	} {
		if !r.helpers[name] {
			t.Errorf("%s never calls Helper", name)
		}
	}
}

// LatestTag passes through after, which receives a pointer to the tag.
func (f *flawed) LatestTag() string {
	tag := f.Fake.LatestTag()
	var err error
	f.apply("LatestTag", "", &tag, &err)
	return tag
}

// wrongLatest makes the nth read of the latest release report another tag.
func wrongLatest(n int) func(string, string, int, any, *error) {
	return func(op, _ string, c int, res any, _ *error) {
		if op == "LatestTag" && c == n {
			*res.(*string) = "v0.0.0"
		}
	}
}

// flawed is a forge that gives the Fake's answers, except where after changes one. after
// receives the operation, the tag (or head>base, or empty) it concerns, how many times
// that operation has run for that key, and pointers to its result and error.
type flawed struct {
	*Fake
	noDrafts bool
	counts   map[string]int
	after    func(op, key string, n int, res any, err *error)
}

func newFlawed(f *Fake, noDrafts bool, after func(op, key string, n int, res any, err *error)) *flawed {
	return &flawed{Fake: f, noDrafts: noDrafts, counts: map[string]int{}, after: after}
}

func (f *flawed) Capabilities() forge.Capabilities {
	if f.noDrafts {
		return forge.Capabilities{}
	}
	return f.Fake.Capabilities()
}

func (f *flawed) apply(op, key string, res any, err *error) {
	f.counts[op+"/"+key]++
	f.after(op, key, f.counts[op+"/"+key], res, err)
}

func (f *flawed) FindOpenPR(head, base string) (*forge.PR, error) {
	pr, err := f.Fake.FindOpenPR(head, base)
	f.apply("FindOpenPR", head+">"+base, &pr, &err)
	return pr, err
}

func (f *flawed) CreatePR(head, base, title, body string) (*forge.PR, error) {
	pr, err := f.Fake.CreatePR(head, base, title, body)
	f.apply("CreatePR", head+">"+base, &pr, &err)
	return pr, err
}

func (f *flawed) UpdatePR(n int, title, body string) (*forge.PR, error) {
	pr, err := f.Fake.UpdatePR(n, title, body)
	f.apply("UpdatePR", "", &pr, &err)
	return pr, err
}

func (f *flawed) MergePR(n int, headSHA, method string) (*forge.PR, error) {
	pr, err := f.Fake.MergePR(n, headSHA, method)
	f.apply("MergePR", "", &pr, &err)
	return pr, err
}

func (f *flawed) FindRelease(tag string) (*forge.Release, error) {
	rel, err := f.Fake.FindRelease(tag)
	f.apply("FindRelease", tag, &rel, &err)
	return rel, err
}

func (f *flawed) StageRelease(tag, target, name, body string, marks forge.Marks) (*forge.Release, error) {
	rel, err := f.Fake.StageRelease(tag, target, name, body, marks)
	f.apply("StageRelease", tag, &rel, &err)
	return rel, err
}

func (f *flawed) PublishRelease(tag, target, name, body string, marks forge.Marks) (*forge.Release, error) {
	rel, err := f.Fake.PublishRelease(tag, target, name, body, marks)
	f.apply("PublishRelease", tag, &rel, &err)
	return rel, err
}

func (f *flawed) AttachAsset(rel forge.Release, name string, body io.ReadSeeker, contentType string) error {
	err := f.Fake.AttachAsset(rel, name, body, contentType)
	f.apply("AttachAsset", rel.Tag, nil, &err)
	return err
}

func (f *flawed) FinalizeRelease(rel forge.Release, marks forge.Marks) (*forge.Release, error) {
	out, err := f.Fake.FinalizeRelease(rel, marks)
	f.apply("FinalizeRelease", rel.Tag, &out, &err)
	return out, err
}

var errDown = errors.New("down")

// failsOp makes the nth run of op for key return errDown.
func failsOp(op, key string, n int) func(string, string, int, any, *error) {
	return func(o, k string, c int, res any, err *error) {
		if o == op && k == key && c == n {
			*err = errDown
		}
	}
}

// editsPR changes the pull request the nth run of op for key returns.
func editsPR(op, key string, n int, edit func(*forge.PR)) func(string, string, int, any, *error) {
	return func(o, k string, c int, res any, err *error) {
		if o != op || k != key || c != n {
			return
		}
		if pr := *res.(**forge.PR); pr != nil {
			edit(pr)
		}
	}
}

// dropsPR makes the nth run of op for key return no pull request and no error.
func dropsPR(op, key string, n int) func(string, string, int, any, *error) {
	return func(o, k string, c int, res any, err *error) {
		if o == op && k == key && c == n {
			*res.(**forge.PR) = nil
		}
	}
}

// editsRelease changes the release the nth run of op for tag returns.
func editsRelease(op, tag string, n int, edit func(*forge.Release)) func(string, string, int, any, *error) {
	return func(o, k string, c int, res any, err *error) {
		if o != op || k != tag || c != n {
			return
		}
		if rel := *res.(**forge.Release); rel != nil {
			edit(rel)
		}
	}
}

// succeeds makes the nth run of op for key report no error.
func succeeds(op, key string, n int) func(string, string, int, any, *error) {
	return func(o, k string, c int, res any, err *error) {
		if o == op && k == key && c == n {
			*err = nil
		}
	}
}

func TestEachExpectationOfTheSuiteCatchesTheFlawItGuardsAgainst(t *testing.T) {
	const pr = "release>main"
	for _, c := range []struct {
		name     string
		noDrafts bool
		without  bool // the Fake is built WithoutDrafts
		after    func(op, key string, n int, res any, err *error)
		want     string
	}{
		{name: "CreatePR fails", after: failsOp("CreatePR", "release>main", 1), want: "CreatePR: down"},
		{name: "CreatePR without a number", after: editsPR("CreatePR", "release>main", 1, func(p *forge.PR) { p.Number = 0 }), want: "want a number and a URL"},
		{name: "CreatePR without a URL", after: editsPR("CreatePR", "release>main", 1, func(p *forge.PR) { p.URL = "" }), want: "want a number and a URL"},
		{name: "CreatePR with another head", after: editsPR("CreatePR", "release>main", 1, func(p *forge.PR) { p.Head = "x" }), want: "the head, base, title and body"},
		{name: "FindOpenPR misses the pull request", after: dropsPR("FindOpenPR", pr, 2), want: "want pull request"},
		{name: "FindOpenPR after UpdatePR fails", after: failsOp("FindOpenPR", pr, 3), want: "FindOpenPR after UpdatePR: down"},
		{name: "FindOpenPR after UpdatePR has the old title", after: editsPR("FindOpenPR", pr, 3, func(p *forge.PR) { p.Title = "title" }), want: "want the new title"},
		{name: "UpdatePR fails", after: failsOp("UpdatePR", "", 1), want: "UpdatePR: down"},
		{name: "UpdatePR of an unknown pull request fails otherwise", after: failsOp("UpdatePR", "", 2), want: "want ErrNotFound"},
		{name: "CreatePR of the pull request to merge fails", after: failsOp("CreatePR", "merge-me>main", 1), want: "CreatePR: down"},
		{name: "MergePR of an unknown pull request must be ErrNotFound", after: failsOp("MergePR", "", 1), want: "want ErrNotFound"},
		{name: "MergePR with a stale head must be ErrHeadMoved", after: succeeds("MergePR", "", 2), want: "want ErrHeadMoved"},
		{name: "MergePR with no head must be refused", after: succeeds("MergePR", "", 3), want: "want an error other than ErrHeadMoved"},
		{name: "MergePR with a stale head closes the pull request", after: dropsPR("FindOpenPR", "merge-me>main", 1), want: "want the pull request"},
		{name: "FindOpenPR after a refused MergePR fails", after: failsOp("FindOpenPR", "merge-me>main", 1), want: "FindOpenPR after a refused MergePR: down"},
		{name: "MergePR fails", after: failsOp("MergePR", "", 4), want: "MergePR: down"},
		{name: "MergePR returns another pull request", after: editsPR("MergePR", "", 4, func(p *forge.PR) { p.Number = 0 }), want: "MergePR = "},
		{name: "StageRelease fails", after: failsOp("StageRelease", "v1.0.0", 1), want: "StageRelease: down"},
		{name: "StageRelease without a URL", after: editsRelease("StageRelease", "v1.0.0", 1, func(r *forge.Release) { r.URL = "" }), want: "an ID, the tag, a URL and Final false"},
		{name: "StageRelease with another name", after: editsRelease("StageRelease", "v1.0.0", 1, func(r *forge.Release) { r.Name = "x" }), want: "the name and body it was given"},
		{name: "FindRelease of a staged release fails", after: failsOp("FindRelease", "v1.0.0", 1), want: "FindRelease of a staged release on a forge with drafts: down"},
		{name: "FindRelease of a staged release is final", after: editsRelease("FindRelease", "v1.0.0", 1, func(r *forge.Release) { r.Final = true }), want: "want it, not final"},
		{name: "FindRelease of a staged release is final without drafts", noDrafts: true, after: editsRelease("FindRelease", "v1.0.0", 1, func(r *forge.Release) { r.Final = true }), want: "want it not final"},
		{name: "FindRelease of a staged release fails without drafts", without: true, noDrafts: true, after: failsOp("FindRelease", "v1.0.0", 1), want: "want ErrNotFound or a release not final"},
		{name: "FinalizeRelease fails", after: failsOp("FinalizeRelease", "v1.0.0", 1), want: "FinalizeRelease: down"},
		{name: "FindRelease after FinalizeRelease fails", after: failsOp("FindRelease", "v1.0.0", 2), want: "FindRelease after FinalizeRelease: down"},
		{name: "FindRelease after FinalizeRelease is not final", after: editsRelease("FindRelease", "v1.0.0", 2, func(r *forge.Release) { r.Final = false }), want: "want it final with its name and body"},
		{name: "FindRelease after FinalizeRelease lacks its assets", after: editsRelease("FindRelease", "v1.0.0", 2, func(r *forge.Release) { r.Assets = nil }), want: "each under its stored name"},
		{name: "StageRelease of the second tag fails", after: failsOp("StageRelease", "v2.0.0", 1), want: "StageRelease: down"},
		{name: "the first AttachAsset fails", after: failsOp("AttachAsset", "v2.0.0", 1), want: "AttachAsset: down"},
		{name: "the second AttachAsset fails", after: failsOp("AttachAsset", "v2.0.0", 2), want: "AttachAsset of a name already attached: down"},
		{name: "FinalizeRelease of the second tag fails", after: failsOp("FinalizeRelease", "v2.0.0", 1), want: "FinalizeRelease: down"},
		{name: "FindRelease of the second tag fails", after: failsOp("FindRelease", "v2.0.0", 2), want: "FindRelease: down"},
		{name: "PublishRelease fails", after: failsOp("PublishRelease", "v3.0.0", 1), want: "PublishRelease: down"},
		{name: "PublishRelease is not final", after: editsRelease("PublishRelease", "v3.0.0", 1, func(r *forge.Release) { r.Final = false }), want: "want a final release with an ID"},
		{name: "FindRelease after PublishRelease fails", after: failsOp("FindRelease", "v3.0.0", 1), want: "FindRelease after PublishRelease: down"},
		{name: "FindRelease after PublishRelease is not final", after: editsRelease("FindRelease", "v3.0.0", 1, func(r *forge.Release) { r.Final = false }), want: "want the final release"},
		{name: "the first PublishRelease of the fourth tag fails", after: failsOp("PublishRelease", "v4.0.0", 1), want: "PublishRelease: down"},
		{name: "a second PublishRelease succeeds", after: succeeds("PublishRelease", "v4.0.0", 2), want: "PublishRelease of a tag with a final release succeeded"},
		{name: "StageRelease over a final release succeeds", after: succeeds("StageRelease", "v4.0.0", 1), want: "StageRelease of a tag with a final release succeeded"},
		{name: "AttachAsset to an unknown release succeeds", after: succeeds("AttachAsset", "v5.0.0", 1), want: "AttachAsset to a release that does not exist succeeded"},
		{name: "FinalizeRelease of an unknown release fails otherwise", after: failsOp("FinalizeRelease", "v5.0.0", 1), want: "FinalizeRelease of a release that does not exist"},
		{name: "the latest release is not the one published as such", after: wrongLatest(1), want: "after publishing with latest ="},
		{name: "a pre-release becomes the latest", after: wrongLatest(2), want: "after publishing a pre-release"},
		{name: "a release not marked latest becomes it", after: wrongLatest(3), want: "after publishing without latest"},
		{name: "a staged release becomes the latest", after: wrongLatest(4), want: "after staging v5.9.2"},
		{name: "finalizing marks the wrong release", after: wrongLatest(9), want: "after finalizing v7.0.0 ="},
		{name: "PublishRelease of a latest release fails", after: failsOp("PublishRelease", "v6.0.0", 1), want: "PublishRelease: down"},
		{name: "PublishRelease of a pre-release fails", after: failsOp("PublishRelease", "v6.1.0-beta.1", 1), want: "PublishRelease of a pre-release: down"},
		{name: "PublishRelease of an older release fails", after: failsOp("PublishRelease", "v5.9.1", 1), want: "PublishRelease not marked latest: down"},
		{name: "StageRelease with marks fails", after: failsOp("StageRelease", "v5.9.2", 1), want: "StageRelease of v5.9.2: down"},
		{name: "FinalizeRelease with marks fails", after: failsOp("FinalizeRelease", "v5.9.2", 1), want: "FinalizeRelease of v5.9.2: down"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := failures(func(testing.TB) forge.Forge {
				fake := NewFake()
				if c.without {
					fake = NewFake(WithoutDrafts())
				}
				return newFlawed(fake, c.noDrafts, c.after)
			})
			if !slices.ContainsFunc(got, func(f string) bool { return strings.Contains(f, c.want) }) {
				t.Errorf("failures = %q, want one containing %q", got, c.want)
			}
		})
	}
}

func TestTheSuiteSendsTheUnknownNumberItMeans(t *testing.T) {
	var fakes []*Fake
	Run(t, func(testing.TB) forge.Forge {
		f := NewFake()
		fakes = append(fakes, f)
		return f
	})
	calls := fakes[0].CallsTo("UpdatePR")
	if len(calls) != 2 || calls[1].Args[0] != 1001 {
		t.Fatalf("UpdatePR calls = %+v, want the second to name pull request 1001", calls)
	}
}

// broken is a Fake whose methods a test replaces.
type broken struct {
	*Fake
	updatePR   func() (*forge.PR, error)
	findOpenPR func() (*forge.PR, error)
}

func (b broken) UpdatePR(n int, title, body string) (*forge.PR, error) {
	if b.updatePR != nil {
		return b.updatePR()
	}
	return b.Fake.UpdatePR(n, title, body)
}

func (b broken) FindOpenPR(head, base string) (*forge.PR, error) {
	if b.findOpenPR != nil {
		return b.findOpenPR()
	}
	return b.Fake.FindOpenPR(head, base)
}

func TestTheSuiteReportsAnUnmetExpectationAndGoesOn(t *testing.T) {
	got := failures(func(testing.TB) forge.Forge {
		return broken{Fake: NewFake(), updatePR: func() (*forge.PR, error) { return &forge.PR{}, nil }}
	})
	if len(got) == 0 || !strings.Contains(got[0], "UpdatePR") {
		t.Fatalf("failures = %q, want UpdatePR reported", got)
	}
}

func TestTheSuiteStopsAtAnOperationThatFails(t *testing.T) {
	got := failures(func(testing.TB) forge.Forge {
		n := 0
		return broken{Fake: NewFake(), findOpenPR: func() (*forge.PR, error) {
			if n++; n > 1 {
				return nil, errors.New("down")
			}
			return nil, nil
		}}
	})
	if len(got) == 0 || !strings.Contains(got[len(got)-1], "FindOpenPR: down") {
		t.Fatalf("failures = %q, want the failing operation named", got)
	}
}
