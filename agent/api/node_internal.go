package api

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bitomia/realm/common"
)

func checkNodeConfig(repository common.NodesRepository, node *common.Node) error {
	var current common.NodeEntry
	var err error
	current, err = repository.GetSelf()

	if err == nil {
		switch {
		case !node.SameNodeStaticConfig(&current.Node):
			return common.ErrNodeConfigMismatch
		case !node.SameLoadsConfig(&current.Node):
			return common.ErrNodeLoadsConfigMismatch
		case !node.SameNodeLiveConfig(&current.Node):
			return common.ErrNodeLiveConfigMismatch
		default:
			return common.ErrNodeAlreadyConfigured
		}
	} else if errors.Is(err, common.ErrNodeNotConfigured) {
		return nil
	}
	return err
}

// checkStaleDeployments returns an error if there are deployments that
// are still present and have changed between the current node config
// and a given planned node config
func checkStaleDeployments(current *common.Node, planned *common.Node, deployments []common.Deployment) error {
	hashes := make(map[string]common.Hash)
	if current != nil {
		for _, load := range current.Loads {
			hashes[load.Name] = load.Hash()
		}
	}

	kept := make(map[string]bool, len(planned.Loads))
	for _, load := range planned.Loads {
		hash, exists := hashes[load.Name]
		kept[load.Name] = exists && hash == load.Hash()
	}

	var stale []string
	for _, deployment := range deployments {
		if !kept[deployment.LoadName] && !slices.Contains(stale, deployment.LoadName) {
			stale = append(stale, deployment.LoadName)
		}
	}

	if len(stale) > 0 {
		slices.Sort(stale)
		return fmt.Errorf("stale deployments still provisioned: %s", strings.Join(stale, ", "))
	}

	return nil
}
