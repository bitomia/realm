package agent

import (
	"net/http"

	"github.com/bitomia/realm/agent/auth"
	"github.com/bitomia/realm/agent/handlers"
)

func createBaseRoutes(router *http.ServeMux) {
	router.HandleFunc("GET /version", handlers.VersionHandler)

	router.Handle("GET /system", auth.WithAuth(handlers.GetSystemInfo))

	router.Handle("GET /node", auth.WithAuth(handlers.GetNodeState))
	router.Handle("GET /node/config", auth.WithAuth(handlers.GetNodeConfig))
	router.Handle("POST /node/config", auth.WithAuth(handlers.LoadNodeConfig))
	router.Handle("DELETE /node/config", auth.WithAuth(handlers.UnloadNodeConfig))
	router.Handle("POST /node/poweron", auth.WithAuth(handlers.PowerOnNode))
	router.Handle("POST /node/poweroff", auth.WithAuth(handlers.PowerOffNode))
	router.Handle("POST /node/shutdown", auth.WithAuth(handlers.ShutdownNode))
	router.Handle("POST /node/restart", auth.WithAuth(handlers.RestartNode))

	router.Handle("GET /loads", auth.WithAuth(handlers.GetLoadsDeploymentsHandler))
	router.Handle("POST /loads/{loadName}/start", auth.WithAuth(handlers.StartLoadDeploymentsHandler))
	router.Handle("POST /loads/{loadName}/provision", auth.WithAuth(handlers.ProvisionLoadHandler))
	router.Handle("POST /loads/{loadName}/deprovision", auth.WithAuth(handlers.DeprovisionLoadDeploymentsHandler))
	router.Handle("POST /loads/{loadName}/stop", auth.WithAuth(handlers.StopLoadDeploymentsHandler))
	router.Handle("POST /loads/{loadName}/kill", auth.WithAuth(handlers.KillLoadDeploymentsHandler))
	router.Handle("GET /loads/{loadName}/stdout", auth.WithAuth(handlers.ReadLoadStdoutHandler))
	router.Handle("GET /loads/{loadName}/stderr", auth.WithAuth(handlers.ReadLoadStderrHandler))

	router.Handle("POST /jobs", auth.WithAuth(handlers.RunJobHandler))
}
