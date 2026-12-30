package leftover

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The test's own binary stands for javo-sandbox: with MARK set it marks
// itself and becomes the command.
func TestMain(m *testing.M) {
	if n, err := strconv.Atoi(os.Getenv("MARK")); err == nil {
		if err := Mark(n); err != nil {
			panic(err)
		}
		sh, _ := exec.LookPath("sh")
		panic(unix.Exec(sh, []string{"sh", "-c", os.Getenv("RUN")}, os.Environ()))
	}
	os.Exit(m.Run())
}

func marked(t *testing.T, mark int, script string) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "MARK="+strconv.Itoa(mark), "RUN="+script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func alive(t *testing.T, file string) bool {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(b))
	if pid == "" {
		return false // ended as it wrote it
	}
	_, err = os.Stat("/proc/" + pid)
	return err == nil && !dead(pid)
}

func TestWhatACommandLeftRunningIsEnded(t *testing.T) {
	dir := t.TempDir()
	left := map[string]string{
		"nohup":  `nohup sh -c 'echo $$ > F; exec sleep 300' >/dev/null 2>&1 &`,
		"setsid": `setsid sh -c 'echo $$ > F; exec sleep 300' >/dev/null 2>&1 &`,
		"forked": `( ( sh -c 'echo $$ > F; trap "" TERM HUP INT; while :; do sleep 1; done' >/dev/null 2>&1 & ) & )`,
		// It lowers its limits to look like another's.
		"disguised": `setsid sh -c 'ulimit -x 2 2>/dev/null; ulimit -q 1000 2>/dev/null; echo $$ > F; exec sleep 300' >/dev/null 2>&1 &`,
		// It is never the same process for long.
		"hopping": `cat > D/hop.sh <<'E'
echo $$ > F
sleep 0.01
sh D/hop.sh &
E
setsid sh D/hop.sh >/dev/null 2>&1 &`,
	}
	for name, script := range left {
		file := filepath.Join(dir, name)
		marked(t, 5, strings.NewReplacer("F", file, "D/", dir+"/").Replace(script)+"\nwhile ! [ -s "+file+" ]; do sleep 0.05; done")
	}
	other := filepath.Join(dir, "other")
	marked(t, 2, `setsid sh -c 'echo $$ > `+other+`; exec sleep 300' >/dev/null 2>&1 & while ! [ -s `+other+` ]; do sleep 0.05; done`)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	if err := Kill(ctx, []int{2}); err != nil {
		t.Fatal(err)
	}
	t.Logf("took %v", time.Since(start))
	for name := range left {
		if alive(t, filepath.Join(dir, name)) {
			t.Errorf("%s: still there", name)
		}
	}
	was, _ := os.ReadFile(filepath.Join(dir, "hopping"))
	time.Sleep(100 * time.Millisecond)
	if now, _ := os.ReadFile(filepath.Join(dir, "hopping")); string(now) != string(was) {
		t.Error("hopping: it went on")
	}
	if !alive(t, other) {
		t.Error("the other answer's was ended")
	}
	if err := Kill(ctx, nil); err != nil || alive(t, other) {
		t.Errorf("the other's was not ended: %v", err)
	}
}
