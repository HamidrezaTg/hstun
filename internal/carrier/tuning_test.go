package carrier

import (
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newFake(up, down int) (*ChunkTuning, *fakeClock) {
	clk := &fakeClock{t: time.Unix(1_000_000, 0)}
	tu := NewChunkTuning(up, down)
	tu.now = clk.now
	tu.lastTrouble = clk.t
	return tu, clk
}

func TestChunkTuningFloorAndCeiling(t *testing.T) {
	tu, clk := newFake(12<<10, 32<<10)
	if up, down := tu.Sizes(); up != 12<<10 || down != 32<<10 {
		t.Fatalf("starts at %d/%d", up, down)
	}
	for i := 0; i < 30; i++ {
		clk.add(time.Hour) // past the shrink gap every time
		tu.Shrink(Up, time.Time{})
		tu.Shrink(Down, time.Time{})
	}
	if up, down := tu.Sizes(); up != 2<<10 || down != 4<<10 {
		t.Fatalf("floor is %d/%d, want 2048/4096", up, down)
	}
	born := clk.t
	for i := 0; i < 200; i++ {
		clk.add(4 * time.Minute)
		tu.Trouble() // keep the reset away: only growth may bring the sizes back
		clk.add(3 * time.Minute)
		tu.Tick(born)
	}
	if up, down := tu.Sizes(); up != 12<<10 || down != 32<<10 {
		t.Fatalf("growth must stop at the configured sizes, got %d/%d", up, down)
	}
}

// Problem 1 of the review: 6 shrinks, then a healthy run must be back at the
// configured sizes in bounded time (here: 6 steps of x1.5 every growAfter, well
// before the 30 minute reset), and the session does not have to end for it.
func TestChunkTuningRecoversAfterSixShrinks(t *testing.T) {
	tu, clk := newFake(12<<10, 32<<10)
	for i := 0; i < 6; i++ {
		clk.add(6 * time.Minute)
		tu.Shrink(Up, time.Time{}) // the last ones stop at the floor
		tu.Shrink(Down, time.Time{})
	}
	if up, down := tu.Sizes(); up > 2<<10 || down > 4<<10 {
		t.Fatalf("after 6 shrinks: %d/%d", up, down)
	}
	born := clk.t // one session, running from here on without trouble
	var took time.Duration
	for took = 0; took < time.Hour; took += 10 * time.Second {
		clk.add(10 * time.Second)
		tu.Tick(born)
		if up, down := tu.Sizes(); up == 12<<10 && down == 32<<10 {
			break
		}
	}
	if took > 20*time.Minute {
		t.Fatalf("took %v to recover", took)
	}
	if st := tu.Stats(); st.Grows < 5 || st.Resets != 0 {
		t.Fatalf("expected recovery by growth: %+v", st)
	}
}

func TestChunkTuningResetsAfterQuietPeriod(t *testing.T) {
	tu, clk := newFake(12<<10, 32<<10)
	clk.add(time.Minute)
	tu.Shrink(Down, time.Time{})
	clk.add(29 * time.Minute)
	tu.Tick(clk.t) // a session that just started: no growth yet, no reset yet
	if _, down := tu.Sizes(); down == 32<<10 {
		t.Fatal("reset too early")
	}
	clk.add(time.Minute)
	tu.Tick(clk.t)
	if st := tu.Stats(); st.Down != 32<<10 || st.Resets != 1 {
		t.Fatalf("no reset after 30 quiet minutes: %+v", st)
	}
}

func TestChunkTuningTroubleDelaysGrowth(t *testing.T) {
	tu, clk := newFake(12<<10, 32<<10)
	clk.add(time.Minute)
	tu.Shrink(Up, time.Time{})
	born := clk.t
	for i := 0; i < 10; i++ {
		clk.add(2 * time.Minute)
		tu.Trouble()
		tu.Tick(born)
	}
	if st := tu.Stats(); st.Grows != 0 {
		t.Fatalf("grew despite trouble every 2 minutes: %+v", st)
	}
	clk.add(3 * time.Minute)
	tu.Tick(born)
	if st := tu.Stats(); st.Grows != 1 {
		t.Fatalf("no growth after 3 quiet minutes: %+v", st)
	}
}

// A burst of stuck sessions from one cause counts once: sessions that were
// already running when the size shrank cannot shrink it again within the gap,
// a session dialed after the shrink (at the new size) can.
func TestChunkTuningShrinkGap(t *testing.T) {
	tu, clk := newFake(12<<10, 32<<10)
	old := clk.t
	clk.add(time.Second)
	if !tu.Shrink(Down, old) {
		t.Fatal("first shrink refused")
	}
	clk.add(time.Second)
	if tu.Shrink(Down, old) {
		t.Fatal("a second session from before the shrink shrank again within the gap")
	}
	if !tu.Shrink(Up, old) {
		t.Fatal("the gap is per direction")
	}
	fresh := clk.t
	clk.add(20 * time.Second)
	if !tu.Shrink(Down, fresh) {
		t.Fatal("a session dialed at the new size must be able to shrink it again")
	}
	clk.add(6 * time.Minute)
	if !tu.Shrink(Down, old) {
		t.Fatal("after the gap any session may shrink")
	}
	if st := tu.Stats(); st.Shrinks != 4 {
		t.Fatalf("%+v", st)
	}
}

// The per-connection budget of chunk_reuse: set once, shrinks by a third per
// evidence (with the shrink gap), stops at its floor, grows back while running
// without trouble and resets after a quiet period, on its own clocks.
func TestChunkTuningBudget(t *testing.T) {
	tu, clk := newFake(12<<10, 32<<10)
	tu.budTrouble = clk.t
	tu.SetBudget(16<<10, 40<<10)
	tu.SetBudget(1, 1) // a second session must not reset it
	if up, down := tu.Budget(); up != 16<<10 || down != 40<<10 {
		t.Fatalf("budget %d/%d", up, down)
	}
	if !tu.ShrinkBudget(Up, time.Time{}, 0) || tu.ShrinkBudget(Up, time.Time{}, 0) {
		t.Fatal("first shrink must apply, a second one within the gap by an old session must not")
	}
	if up, _ := tu.Budget(); up != 16<<10*2/3 {
		t.Fatalf("after one shrink: %d", up)
	}
	for i := 0; i < 20; i++ {
		clk.add(time.Hour)
		tu.ShrinkBudget(Up, time.Time{}, 0)
		tu.ShrinkBudget(Down, time.Time{}, 0)
	}
	if up, down := tu.Budget(); up != 4<<10 || down != 8<<10 {
		t.Fatalf("floor %d/%d", up, down)
	}
	if up, down := tu.Sizes(); up != 12<<10 || down != 32<<10 {
		t.Fatalf("budget shrinks touched the chunk sizes: %d/%d", up, down)
	}
	born := clk.t
	for i := 0; i < 5; i++ {
		clk.add(3 * time.Minute)
		tu.Tick(born)
	}
	if up, down := tu.Budget(); up != 16<<10 || down != 40<<10 {
		t.Fatalf("growth must come back to the configured budget: %d/%d", up, down)
	}
	tu.ShrinkBudget(Down, born.Add(time.Hour*100), 20<<10)
	if _, down := tu.Budget(); down != 20<<10 {
		t.Fatalf("a shrink with a seen limit goes straight to it: %d", down)
	}
	clk.add(31 * time.Minute)
	tu.Tick(clk.t)
	if _, down := tu.Budget(); down != 40<<10 {
		t.Fatalf("no reset after a quiet period: %d", down)
	}
}
