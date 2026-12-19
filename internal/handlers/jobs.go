package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/companies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/ghost"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/replies"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type JobsHandler struct {
	DB    *gorm.DB
	Ghost *ghost.Service
}

// annotate adds what handlers fill in on top of stored jobs: the employer's
// visa history, how often they reply, and whether the job still looks open.
func (h *JobsHandler) annotate(c *gin.Context, jobs []models.Job) error {
	ctx := c.Request.Context()
	if err := visa.Attach(ctx, h.DB, jobs); err != nil {
		return err
	}
	if err := replies.Attach(ctx, h.DB, uid(c), jobs); err != nil {
		return err
	}
	if h.Ghost != nil {
		return h.Ghost.Attach(ctx, jobs)
	}
	return nil
}

var validStatuses = map[string]bool{
	models.JobStatusNew: true, models.JobStatusReady: true,
	models.JobStatusApplied: true, models.JobStatusSkipped: true, models.JobStatusSaved: true,
}

// List returns jobs, newest first (sort=match: best match first).
// Untouched jobs from hidden companies (and staffing agencies, when the user
// hides them) are left out.
// Filters: status (one, or several separated by commas), route (auto|manual), work_site, ats, q (title/company search),
// visa (likely: the posting offers sponsorship or the employer has filed
// H-1Bs, and the posting doesn't rule it out; open: the posting doesn't rule
// it out), outcome (any: has an outcome; or one outcome).
// Paging: limit (default 50, max 200), offset.
func (h *JobsHandler) List(c *gin.Context) {
	q := h.DB.WithContext(c.Request.Context()).Model(&models.Job{}).Where("user_id = ?", uid(c))
	q = companies.Visible(q, uid(c))
	if s := c.Query("status"); s != "" {
		q = q.Where("status IN ?", strings.Split(s, ","))
	}
	if r := c.Query("route"); r != "" {
		q = q.Where("apply_route = ?", r)
	}
	if w := c.Query("work_site"); w != "" {
		q = q.Where("work_site = ?", w)
	}
	if a := c.Query("ats"); a != "" {
		q = q.Where("apply_ats = ?", a)
	}
	switch c.Query("visa") {
	case "likely":
		// H-1B filings count only for US jobs (or jobs with no country).
		q = q.Where("visa_posting <> ? AND (visa_posting = ? OR (upper(country) IN ('', 'US') AND company_key IN (SELECT name_key FROM sponsor_employers WHERE filings > 0)))",
			models.VisaNo, models.VisaYes)
	case "open":
		q = q.Where("visa_posting <> ?", models.VisaNo)
	}
	if c.Query("cap_exempt") == "1" {
		q = q.Where("cap_exempt <> ''")
	}
	if o := c.Query("outcome"); o == "any" {
		q = q.Where("outcome <> ''")
	} else if o != "" {
		q = q.Where("outcome = ?", o)
	}
	if text := c.Query("q"); text != "" {
		like := "%" + text + "%"
		q = q.Where("title ILIKE ? OR company ILIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		dbError(c, err)
		return
	}
	order := "posted_at DESC NULLS LAST, id DESC"
	switch c.Query("sort") {
	case "match":
		order = "match_score DESC NULLS LAST, " + order
	case "updated":
		order = "updated_at DESC, id DESC"
	}
	var jobs []models.Job
	err := q.Omit("description").
		Order(order).
		Limit(queryInt(c, "limit", 50, 200)).
		Offset(queryInt(c, "offset", 0, 1<<30)).
		Find(&jobs).Error
	if err == nil {
		err = h.annotate(c, jobs)
	}
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"jobs": jobs, "total": total})
}

func (h *JobsHandler) Get(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var job models.Job
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	one := []models.Job{job}
	if err := h.annotate(c, one); err != nil {
		dbError(c, err)
		return
	}
	// H-1B pay only means something for US jobs.
	if cc := strings.ToUpper(job.Country); cc == "" || cc == "US" {
		similar, all, err := visa.Wages(c.Request.Context(), h.DB, job.CompanyKey, job.Title, 3)
		if err != nil {
			dbError(c, err)
			return
		}
		if all != nil {
			one[0].H1BWages = append(similar, *all)
		}
	}
	c.JSON(http.StatusOK, one[0])
}

type updateJobRequest struct {
	Status *string `json:"status"`
	// Outcome is what happened after applying; setting one marks the job applied.
	Outcome *string `json:"outcome"`
	// NoReply: the user checked and there's no reply yet.
	NoReply bool `json:"no_reply"`
}

func (h *JobsHandler) Update(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var req updateJobRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err.Error())
		return
	}
	if req.Status == nil && req.Outcome == nil && !req.NoReply {
		badRequest(c, "send a status, an outcome or no_reply")
		return
	}
	if req.Status != nil && !validStatuses[*req.Status] {
		badRequest(c, "status must be one of: new, saved, ready, applied, skipped")
		return
	}
	if req.Outcome != nil && !models.ValidOutcome(*req.Outcome) {
		badRequest(c, "outcome must be one of: replied, interview, offer, rejected, or empty")
		return
	}
	var job models.Job
	db := h.DB.WithContext(c.Request.Context())
	if err := db.Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	now := time.Now()
	updates := map[string]any{}
	status := job.Status
	if req.Status != nil {
		status = *req.Status
	}
	if req.Outcome != nil && *req.Outcome != job.Outcome {
		updates["outcome"] = *req.Outcome
		if *req.Outcome == models.OutcomeNone {
			updates["outcome_at"] = nil
		} else {
			updates["outcome_at"] = now
			status = models.JobStatusApplied // an outcome means they applied
		}
	}
	if status != job.Status {
		updates["status"] = status
	}
	// Moving a job back from applied (on the pipeline, say) means it
	// wasn't sent after all.
	if job.Status == models.JobStatusApplied && status != models.JobStatusApplied {
		updates["applied_at"], updates["outcome"], updates["outcome_at"] = nil, models.OutcomeNone, nil
		updates["reply_check_at"], updates["no_reply_at"], updates["followed_up_at"], updates["follow_ups"] = nil, nil, nil, 0
	}
	if status == models.JobStatusApplied && job.AppliedAt == nil {
		updates["applied_at"] = now
	}
	if req.NoReply {
		if job.Status != models.JobStatusApplied || (req.Outcome != nil && *req.Outcome != "") || (req.Outcome == nil && job.Outcome != "") {
			conflict(c, "only an application still waiting for an answer can have no reply")
			return
		}
		updates["no_reply_at"] = now
	}
	if len(updates) > 0 {
		if err := db.Model(&job).Updates(updates).Error; err != nil {
			dbError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, job)
}

// VisaData says whether H-1B filing data has been imported, and for which year.
func (h *JobsHandler) VisaData(c *gin.Context) {
	var row struct {
		Employers  int64
		FiscalYear string
	}
	err := h.DB.WithContext(c.Request.Context()).Raw(
		"SELECT COUNT(*) AS employers, COALESCE(MAX(fiscal_year), '') AS fiscal_year FROM sponsor_employers").Scan(&row).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"loaded": row.Employers > 0, "employers": row.Employers, "fiscal_year": row.FiscalYear})
}

// Freshness re-reads the job's careers page when our last read is old (the
// board is public: nothing about the user is sent), then says whether the
// job still looks open, with how often the employer replies.
func (h *JobsHandler) Freshness(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var job models.Job
	if err := h.DB.WithContext(c.Request.Context()).Omit("description").Where("user_id = ?", uid(c)).First(&job, id).Error; err != nil {
		dbError(c, err)
		return
	}
	if h.Ghost != nil {
		if err := h.Ghost.Refresh(c.Request.Context(), job); err != nil {
			dbError(c, err)
			return
		}
	}
	one := []models.Job{job}
	if err := h.annotate(c, one); err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"freshness": one[0].Freshness, "replies": one[0].Replies})
}

// Replies lists employers with enough recorded applications to show how
// often they answer (q filters by name).
func (h *JobsHandler) Replies(c *gin.Context) {
	q := c.Query("q")
	if len([]rune(q)) > 100 {
		badRequest(c, "q is too long")
		return
	}
	list, err := replies.Companies(c.Request.Context(), h.DB, q, queryInt(c, "limit", 50, 100))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"companies": list, "min_applications": replies.MinApplications,
		"min_people": replies.MinUsers, "wait_days": replies.WaitDays,
	})
}
