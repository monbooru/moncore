//go:build !windows

package desktop

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func processGone(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(stat))
	return len(fields) > 2 && fields[2] == "Z"
}

func TestKillTreeReachesTheChildOfAWrapper(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc here")
	}
	cmd := exec.Command("sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!; wait")
	OwnTree(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	if err := KillTree(cmd); err != nil {
		t.Error(err)
	}
	_ = cmd.Wait()
	for deadline := time.Now().Add(2 * time.Second); !processGone(child); {
		if time.Now().After(deadline) {
			t.Fatalf("the child %d outlived its wrapper", child)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
