package cloudinit

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/bitomia/realm/common"
	"github.com/bitomia/realm/common/cloudinit"
)

var (
	mu    sync.RWMutex
	nodes = make(map[string]*cloudinit.CloudInit)
)

func RegisterNode(node *common.Node) error {
	if node == nil {
		return fmt.Errorf("node cannot be nil")
	}
	if node.CloudInit == nil {
		return fmt.Errorf("node %s has no cloud-init config", node.Name)
	}

	mu.Lock()
	defer mu.Unlock()
	nodes[node.Name] = node.CloudInit
	return nil
}

func UnregisterNode(nodeName string) error {
	mu.Lock()
	defer mu.Unlock()

	if _, exists := nodes[nodeName]; !exists {
		return fmt.Errorf("node %s not registered", nodeName)
	}
	delete(nodes, nodeName)
	return nil
}

func RequestHandler(w http.ResponseWriter, r *http.Request) {
	nodeName := r.PathValue("nodeName")
	dataType := r.PathValue("dataType")

	slog.Info("cloudinit.RequestHandler", "node", nodeName, "data", dataType)

	mu.RLock()
	defer mu.RUnlock()

	ci, exists := nodes[nodeName]

	if !exists {
		http.NotFound(w, r)
		return
	}

	var data any
	switch dataType {
	case "meta-data":
		if ci.MetaData == nil {
			w.WriteHeader(http.StatusOK)
			return
		}
		data = ci.MetaData
	case "user-data":
		if ci.UserData == nil {
			w.WriteHeader(http.StatusOK)
			return
		}
		data = ci.UserData
	case "network-config":
		if ci.NetworkConfig == nil {
			w.WriteHeader(http.StatusOK)
			return
		}
		data = ci.NetworkConfig
	default:
		http.NotFound(w, r)
		return
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(data); err != nil {
		http.Error(w, "failed to marshal cloud-init data", http.StatusInternalServerError)
		return
	}
	_ = enc.Close()

	w.Header().Set("Content-Type", "text/cloud-config")
	if dataType == "user-data" {
		_, _ = w.Write([]byte("#cloud-config\n"))
	}
	_, _ = w.Write(buf.Bytes())
}

func Initialize(router *http.ServeMux) error {
	if router == nil {
		return fmt.Errorf("router cannot be nil on cloudinit.Initialize")
	}

	router.HandleFunc("GET /cloudinit/{nodeName}/{dataType}", RequestHandler)

	return nil
}
