package handlers

import (
	"errors"
	"net/http"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/offer"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// OfferHandler serves the offer negotiation copilot.
type OfferHandler struct {
	DB    *gorm.DB
	Offer *offer.Service
}

func (h *OfferHandler) job(c *gin.Context) (*models.Job, bool) {
	id, ok := idParam(c)
	if !ok {
		return nil, false
	}
	var job models.Job
	if err := h.DB.WithContext(c.Request.Context()).Omit("description").Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &job, true
}

func (h *OfferHandler) profile(c *gin.Context) (*models.Profile, error) {
	var p models.Profile
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &p, err
}

// respond sends the offer (nil when none) with the ranges to compare it with.
func (h *OfferHandler) respond(c *gin.Context, status int, job *models.Job, o *models.Offer) {
	p, err := h.profile(c)
	if err != nil {
		dbError(c, err)
		return
	}
	cur := offer.Currency(*job, p)
	if o != nil {
		cur = o.Currency
		if err := h.Offer.Fresh(c.Request.Context(), o); err != nil {
			dbError(c, err)
			return
		}
	}
	bench, err := offer.Benchmarks(c.Request.Context(), h.DB, *job, p, cur)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(status, gin.H{
		"offer": o, "benchmarks": bench, "currency": cur, "ai_enabled": h.Offer.Enabled(),
		"priorities": offer.Priorities,
	})
}

func (h *OfferHandler) find(c *gin.Context, jobID uint) (*models.Offer, error) {
	var o models.Offer
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ? AND job_id = ?", uid(c), jobID).Take(&o).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &o, err
}

// Get returns the job's offer and the ranges. GET /jobs/:id/offer
func (h *OfferHandler) Get(c *gin.Context) {
	job, ok := h.job(c)
	if !ok {
		return
	}
	o, err := h.find(c, job.ID)
	if err != nil {
		dbError(c, err)
		return
	}
	h.respond(c, http.StatusOK, job, o)
}

// Save stores the offer's details. PUT /jobs/:id/offer
func (h *OfferHandler) Save(c *gin.Context) {
	job, ok := h.job(c)
	if !ok {
		return
	}
	var in offer.Input
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "send the offer's details")
		return
	}
	o, err := h.find(c, job.ID)
	if err != nil {
		dbError(c, err)
		return
	}
	if o == nil {
		o = &models.Offer{UserID: uid(c), JobID: job.ID}
	} else if o.Status == models.OfferWriting {
		conflict(c, "The plan is being written. Wait for it to finish.")
		return
	}
	if err := in.Apply(o); err != nil {
		badRequest(c, capitalize(err.Error()))
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Save(o).Error; err != nil {
		dbError(c, err)
		return
	}
	h.respond(c, http.StatusOK, job, o)
}

// Plan starts writing the negotiation plan. POST /jobs/:id/offer/plan
func (h *OfferHandler) Plan(c *gin.Context) {
	job, ok := h.job(c)
	if !ok {
		return
	}
	o, err := h.Offer.Write(c.Request.Context(), uid(c), job.ID)
	switch {
	case errors.Is(err, offer.ErrNoAI):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "The offer copilot needs ANTHROPIC_API_KEY on the server."})
		return
	case errors.Is(err, offer.ErrNoOffer), errors.Is(err, offer.ErrNoBase), errors.Is(err, offer.ErrBusy):
		conflict(c, capitalize(err.Error())+".")
		return
	case err != nil:
		dbError(c, err)
		return
	}
	h.respond(c, http.StatusAccepted, job, o)
}

// Result records how the offer ended. PATCH /jobs/:id/offer {result, final_base}
func (h *OfferHandler) Result(c *gin.Context) {
	job, ok := h.job(c)
	if !ok {
		return
	}
	var req struct {
		Result    string  `json:"result"`
		FinalBase float64 `json:"final_base"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "send a result")
		return
	}
	if err := offer.ValidResult(req.Result, req.FinalBase); err != nil {
		badRequest(c, capitalize(err.Error()))
		return
	}
	o, err := offer.SetResult(c.Request.Context(), h.DB, uid(c), job.ID, req.Result, req.FinalBase)
	if err != nil {
		dbError(c, err)
		return
	}
	h.respond(c, http.StatusOK, job, o)
}

// Delete removes the offer and its plan. DELETE /jobs/:id/offer
func (h *OfferHandler) Delete(c *gin.Context) {
	job, ok := h.job(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ? AND job_id = ?", uid(c), job.ID).Delete(&models.Offer{}).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
