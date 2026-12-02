package agent

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestJobsRouteIsRegistered(t *testing.T) {
	router := http.NewServeMux()
	createBaseRoutes(router)

	_, pattern := router.Handler(httptest.NewRequest(http.MethodPost, "/jobs", nil))
	assert.Equal(t, "POST /jobs", pattern, "POST /jobs must be routed")
}

func TestJobsRouteRejectsOtherMethods(t *testing.T) {
	router := http.NewServeMux()
	createBaseRoutes(router)

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/jobs", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code, "%s /jobs must not be routed", method)
	}
}
