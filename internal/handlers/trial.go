package handlers

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// TrialHandler serves the free trial: its state, extension requests, and
// the admin review of those requests.
type TrialHandler struct {
	DB *gorm.DB
	// Admins (lowercased emails) can approve or decline requests.
	Admins []string
}

// IsAdmin reports whether the user can review trial requests.
func (h *TrialHandler) IsAdmin(u *models.User) bool {
	return u != nil && slices.Contains(h.Admins, strings.ToLower(u.Email))
}

// trialState is what the dashboard shows about the trial.
type trialState struct {
	Trial models.Trial `json:"trial"`
	// Latest extension request, if any.
	Request *models.TrialExtensionRequest `json:"request"`
	// CanRequest says whether the user may ask for more time now; if not,
	// RequestBlocked says why.
	CanRequest     bool   `json:"can_request"`
	RequestBlocked string `json:"request_blocked,omitempty"`
}

func (h *TrialHandler) state(db *gorm.DB, u *models.User) (trialState, error) {
	var reqs []models.TrialExtensionRequest
	if err := db.Where("user_id = ?", u.ID).Order("id DESC").Find(&reqs).Error; err != nil {
		return trialState{}, err
	}
	now := time.Now()
	st := trialState{Trial: u.TrialAt(now)}
	if len(reqs) > 0 {
		st.Request = &reqs[0]
	}
	st.CanRequest, st.RequestBlocked = models.CanAskForTrial(*u, reqs, now)
	return st, nil
}

// Get is the trial and any extension request. GET /trial
func (h *TrialHandler) Get(c *gin.Context) {
	st, err := h.state(h.DB.WithContext(c.Request.Context()), currentUser(c))
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

const maxReasonLen = 1000

// RequestExtension asks for a longer trial. POST /trial/extension {"reason"}
func (h *TrialHandler) RequestExtension(c *gin.Context) {
	var body struct {
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if utf8.RuneCountInString(reason) > maxReasonLen {
		badRequest(c, "keep the note under 1000 characters")
		return
	}
	user := currentUser(c)
	var st trialState
	err := h.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		// One request at a time per user, even if two arrive together.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&models.User{}, user.ID).Error; err != nil {
			return err
		}
		cur, err := h.state(tx, user)
		if err != nil {
			return err
		}
		if !cur.CanRequest {
			return errBlocked(cur.RequestBlocked)
		}
		if err := tx.Create(&models.TrialExtensionRequest{UserID: user.ID, Reason: reason, Status: models.TrialRequestPending}).Error; err != nil {
			return err
		}
		st, err = h.state(tx, user)
		return err
	})
	var blocked errBlocked
	if errors.As(err, &blocked) {
		c.JSON(http.StatusConflict, gin.H{"error": string(blocked)})
		return
	}
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, st)
}

type errBlocked string

func (e errBlocked) Error() string { return string(e) }

// --- Admin ---

// RequireAdmin lets only admins through (404 for everyone else, so the
// routes don't advertise themselves).
func (h *TrialHandler) RequireAdmin(c *gin.Context) {
	if !h.IsAdmin(currentUser(c)) {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.Next()
}

type adminRequest struct {
	models.TrialExtensionRequest
	Email       string       `json:"email"`
	Name        string       `json:"name"`
	SignedUpAt  time.Time    `json:"signed_up_at"`
	Trial       models.Trial `json:"trial"`
	EarlierAsks int          `json:"earlier_requests"`
}

// ListRequests lists extension requests, pending first.
// GET /admin/trial-requests?status=pending|decided
func (h *TrialHandler) ListRequests(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	q := db.Model(&models.TrialExtensionRequest{})
	if c.Query("status") == "decided" {
		q = q.Where("status <> ?", models.TrialRequestPending).Order("decided_at DESC").Limit(50)
	} else {
		q = q.Where("status = ?", models.TrialRequestPending).Order("id")
	}
	var reqs []models.TrialExtensionRequest
	if err := q.Find(&reqs).Error; err != nil {
		dbError(c, err)
		return
	}
	ids := make([]uint, 0, len(reqs))
	for _, r := range reqs {
		ids = append(ids, r.UserID)
	}
	var users []models.User
	var profiles []models.Profile
	var counts []struct {
		UserID uint
		N      int
	}
	if len(ids) > 0 {
		if err := db.Where("id IN ?", ids).Find(&users).Error; err != nil {
			dbError(c, err)
			return
		}
		if err := db.Select("user_id", "first_name", "last_name").Where("user_id IN ?", ids).Find(&profiles).Error; err != nil {
			dbError(c, err)
			return
		}
		if err := db.Model(&models.TrialExtensionRequest{}).Select("user_id, count(*) AS n").
			Where("user_id IN ?", ids).Group("user_id").Scan(&counts).Error; err != nil {
			dbError(c, err)
			return
		}
	}
	byID := map[uint]models.User{}
	for _, u := range users {
		byID[u.ID] = u
	}
	names := map[uint]string{}
	for _, p := range profiles {
		names[p.UserID] = strings.TrimSpace(p.FirstName + " " + p.LastName)
	}
	asked := map[uint]int{}
	for _, n := range counts {
		asked[n.UserID] = n.N
	}
	now := time.Now()
	out := make([]adminRequest, 0, len(reqs))
	for _, r := range reqs {
		u := byID[r.UserID]
		out = append(out, adminRequest{
			TrialExtensionRequest: r,
			Email:                 u.Email,
			Name:                  names[r.UserID],
			SignedUpAt:            u.CreatedAt,
			Trial:                 u.TrialAt(now),
			EarlierAsks:           asked[r.UserID] - 1,
		})
	}
	c.JSON(http.StatusOK, gin.H{"requests": out})
}

const maxExtensionDays = 90

// Decide approves or declines a request. Approving extends the trial by
// Days from its end, or from now if it has already ended.
// POST /admin/trial-requests/:id {"decision": "approve"|"decline", "days", "response"}
func (h *TrialHandler) Decide(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var body struct {
		Decision string `json:"decision"`
		Days     int    `json:"days"`
		Response string `json:"response"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	body.Response = strings.TrimSpace(body.Response)
	if utf8.RuneCountInString(body.Response) > maxReasonLen {
		badRequest(c, "keep the note under 1000 characters")
		return
	}
	switch body.Decision {
	case "approve":
		if body.Days < 1 || body.Days > maxExtensionDays {
			badRequest(c, "days must be between 1 and 90")
			return
		}
	case "decline":
		body.Days = 0
	default:
		badRequest(c, `decision must be "approve" or "decline"`)
		return
	}
	var req models.TrialExtensionRequest
	err := h.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&req, id).Error; err != nil {
			return err
		}
		if req.Status != models.TrialRequestPending {
			return errBlocked("This request was already " + req.Status + ".")
		}
		now := time.Now()
		status := models.TrialRequestDeclined
		if body.Decision == "approve" {
			status = models.TrialRequestApproved
			var u models.User
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&u, req.UserID).Error; err != nil {
				return err
			}
			from := u.TrialAt(now).EndsAt
			if from.Before(now) {
				from = now
			}
			end := from.AddDate(0, 0, body.Days)
			if err := tx.Model(&u).Update("trial_ends_at", end).Error; err != nil {
				return err
			}
		}
		req.Status, req.Days, req.Response, req.DecidedAt = status, body.Days, body.Response, &now
		return tx.Save(&req).Error
	})
	var blocked errBlocked
	if errors.As(err, &blocked) {
		c.JSON(http.StatusConflict, gin.H{"error": string(blocked)})
		return
	}
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, req)
}
