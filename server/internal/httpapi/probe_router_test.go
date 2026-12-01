package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"cfw-policy-llm-agent/server/internal/app"
	"github.com/gin-gonic/gin"
)

// NewProbeTestRouter exposes a synthetic workload only to scheduler and event tests.
func NewProbeTestRouter(engine *app.Engine, token string) (*gin.Engine, error) {
	r, err := New(engine, token)
	if err != nil {
		return nil, err
	}
	a := &API{engine: engine, streams: make(chan struct{}, 8)}
	r.POST("/api/v1/e0/jobs", a.create)
	r.GET("/api/v1/e0/jobs/:id", a.checkProbeJob, a.job)
	r.GET("/api/v1/e0/jobs/:id/events", a.checkProbeJob, a.events)
	r.GET("/api/v1/e0/jobs/:id/events/stream", a.checkProbeJob, a.stream)
	r.POST("/api/v1/e0/jobs/:id/cancel", a.checkProbeJob, a.cancel)
	return r, nil
}

func (a *API) checkProbeJob(c *gin.Context) {
	j, err := a.engine.Store.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		storeError(c, err)
		return
	}
	if j.Kind != "e0_probe" {
		fail(c, 404, "NOT_FOUND", "task is unavailable at this route")
		return
	}
	c.Next()
}

type CreateJob struct {
	ConversationID  string `json:"conversation_id" binding:"required"`
	ClientRequestID string `json:"client_request_id" binding:"required"`
}

func (a *API) create(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var req CreateJob
	d := json.NewDecoder(c.Request.Body)
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || !validID(req.ConversationID) || !validID(req.ClientRequestID) {
		fail(c, 422, "INVALID_REQUEST", "bounded identifiers required; unknown fields rejected")
		return
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		fail(c, 422, "INVALID_REQUEST", "one JSON object required")
		return
	}
	j, replay, err := a.engine.Create(c.Request.Context(), req.ConversationID, req.ClientRequestID)
	if errors.Is(err, app.ErrStopping) {
		fail(c, 503, "SERVER_STOPPING", "server is stopping; new execution is closed")
		return
	}
	if err != nil {
		storeError(c, err)
		return
	}
	status := 202
	if replay {
		status = 200
	}
	c.JSON(status, j)
}

func validID(s string) bool {
	if len(s) == 0 || len(s) > 80 {
		return false
	}
	for _, v := range s {
		if !((v >= 'a' && v <= 'z') || (v >= 'A' && v <= 'Z') || (v >= '0' && v <= '9') || v == '_' || v == '-') {
			return false
		}
	}
	return true
}
