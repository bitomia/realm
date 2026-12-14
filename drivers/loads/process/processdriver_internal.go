package process

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/bitomia/realm/internal/proc"
)

type startedProcess struct {
	process *os.Process
	wait    func() error
	inGroup bool
}

func retrieveProcessByName(name string) (*proc.Process, error) {
	procs, err := proc.Processes()
	if err != nil {
		return nil, fmt.Errorf("failed to list processes: %w", err)
	}

	for _, p := range procs {
		pName, err := p.Name()
		if err != nil {
			continue
		}

		if (runtime.GOOS == "windows" && strings.EqualFold(pName, name)) || pName == name {
			return p, nil
		}
	}

	return nil, nil
}

func (p *ProcessDriver) shallUseProcessName() bool {
	return p.config.UseProcessName != nil && *p.config.UseProcessName
}

func (p *ProcessDriver) isInteractive() bool {
	return p.config.Interactive != nil && *p.config.Interactive
}
