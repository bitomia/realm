//go:build windows

package exec

import (
	"os/exec"

	"github.com/bitomia/realm/common"
)

func newProcessGroup(cmd *exec.Cmd) (*common.ProcessGroup, error) {
	return common.NewProcessGroup(cmd, common.ProcessGroupOptions{KillOnClose: true})
}
