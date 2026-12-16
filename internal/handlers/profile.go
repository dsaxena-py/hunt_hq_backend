package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/resume"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MaxResumeBytes is the largest resume upload accepted.
const MaxResumeBytes = 5 << 20

type ProfileHandler struct {
	DB     *gorm.DB
	Resume *resume.Service
}

type profileResponse struct {
	Email     string          `json:"email"`
	Profile   *models.Profile `json:"profile"`
	Resume    *models.Resume  `json:"resume"`
	AIEnabled bool            `json:"ai_enabled"` // resumes are read and can be tailored
}

func (h *ProfileHandler) Get(c *gin.Context) {
	user := currentUser(c)
	db := h.DB.WithContext(c.Request.Context())
	profile := models.Profile{UserID: user.ID}
	if err := db.FirstOrCreate(&profile, models.Profile{UserID: user.ID}).Error; err != nil {
		dbError(c, err)
		return
	}
	resp := profileResponse{Email: user.Email, Profile: &profile, AIEnabled: h.Resume.Enabled()}
	var resume models.Resume
	err := db.Omit("data").Where("user_id = ?", user.ID).First(&resume).Error
	if err == nil {
		resp.Resume = &resume
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, resp)
}

// profileRequest is the full editable profile. Every field is replaced.
type profileRequest struct {
	FirstName         string   `json:"first_name"`
	LastName          string   `json:"last_name"`
	Phone             string   `json:"phone"`
	City              string   `json:"city"`
	State             string   `json:"state"`
	Country           string   `json:"country"`
	LinkedInURL       string   `json:"linkedin_url"`
	GitHubURL         string   `json:"github_url"`
	PortfolioURL      string   `json:"portfolio_url"`
	CurrentTitle      string   `json:"current_title"`
	CurrentCompany    string   `json:"current_company"`
	YearsExperience   *int     `json:"years_experience"`
	WorkAuthorization string   `json:"work_authorization"`
	NeedsSponsorship  *bool    `json:"needs_sponsorship"`
	WillingToRelocate *bool    `json:"willing_to_relocate"`
	TargetTitles      []string `json:"target_titles"`
	TargetLocations   []string `json:"target_locations"`
	RemotePreference  string   `json:"remote_preference"`
	MinSalary         *int     `json:"min_salary"`
	SalaryCurrency    string   `json:"salary_currency"`
}

var (
	validWorkAuth = map[string]bool{"": true, models.WorkAuthCitizen: true, models.WorkAuthPermanent: true,
		models.WorkAuthVisa: true, models.WorkAuthStudent: true, models.WorkAuthNeedsPermit: true}
	validRemote = map[string]bool{"": true, models.RemoteAny: true, models.RemoteOnly: true,
		models.RemoteHybrid: true, models.RemoteOnsite: true}
)

func (r *profileRequest) validate() string {
	trim := func(ps ...*string) {
		for _, p := range ps {
			*p = strings.TrimSpace(*p)
		}
	}
	trim(&r.FirstName, &r.LastName, &r.Phone, &r.City, &r.State, &r.Country, &r.LinkedInURL, &r.GitHubURL,
		&r.PortfolioURL, &r.CurrentTitle, &r.CurrentCompany, &r.WorkAuthorization, &r.RemotePreference, &r.SalaryCurrency)

	for name, v := range map[string]string{"first name": r.FirstName, "last name": r.LastName, "phone": r.Phone,
		"city": r.City, "state": r.State, "country": r.Country, "current title": r.CurrentTitle, "current company": r.CurrentCompany} {
		if len(v) > 200 {
			return name + " is too long"
		}
	}
	for name, p := range map[string]*string{"LinkedIn URL": &r.LinkedInURL, "GitHub URL": &r.GitHubURL, "portfolio URL": &r.PortfolioURL} {
		if *p == "" {
			continue
		}
		if !strings.Contains(*p, "://") {
			*p = "https://" + *p
		}
		u, err := url.Parse(*p)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.Contains(u.Host, ".") || len(*p) > 500 {
			return name + " must be a valid link, e.g. https://linkedin.com/in/you"
		}
	}
	if r.YearsExperience != nil && (*r.YearsExperience < 0 || *r.YearsExperience > 70) {
		return "years of experience must be between 0 and 70"
	}
	if r.MinSalary != nil && (*r.MinSalary < 0 || *r.MinSalary > 100_000_000) {
		return "minimum salary must be a positive number"
	}
	if !validWorkAuth[r.WorkAuthorization] {
		return "invalid work authorization"
	}
	if !validRemote[r.RemotePreference] {
		return "invalid remote preference"
	}
	r.SalaryCurrency = strings.ToUpper(r.SalaryCurrency)
	if r.SalaryCurrency != "" && len(r.SalaryCurrency) != 3 {
		return "currency must be a 3-letter code, e.g. USD"
	}
	var err string
	r.TargetTitles, err = cleanList(r.TargetTitles, "target titles")
	if err != "" {
		return err
	}
	r.TargetLocations, err = cleanList(r.TargetLocations, "target locations")
	return err
}

func cleanList(in []string, name string) ([]string, string) {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[strings.ToLower(v)] {
			continue
		}
		if len(v) > 100 {
			return nil, name + ": each entry must be under 100 characters"
		}
		seen[strings.ToLower(v)] = true
		out = append(out, v)
	}
	if len(out) > 20 {
		return nil, name + ": at most 20 entries"
	}
	return out, ""
}

func (h *ProfileHandler) Update(c *gin.Context) {
	var req profileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, "invalid request")
		return
	}
	if msg := req.validate(); msg != "" {
		badRequest(c, msg)
		return
	}
	p := models.Profile{
		UserID:            uid(c),
		FirstName:         req.FirstName,
		LastName:          req.LastName,
		Phone:             req.Phone,
		City:              req.City,
		State:             req.State,
		Country:           req.Country,
		LinkedInURL:       req.LinkedInURL,
		GitHubURL:         req.GitHubURL,
		PortfolioURL:      req.PortfolioURL,
		CurrentTitle:      req.CurrentTitle,
		CurrentCompany:    req.CurrentCompany,
		YearsExperience:   req.YearsExperience,
		WorkAuthorization: req.WorkAuthorization,
		NeedsSponsorship:  req.NeedsSponsorship,
		WillingToRelocate: req.WillingToRelocate,
		TargetTitles:      req.TargetTitles,
		TargetLocations:   req.TargetLocations,
		RemotePreference:  req.RemotePreference,
		MinSalary:         req.MinSalary,
		SalaryCurrency:    req.SalaryCurrency,
	}
	err := h.DB.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		UpdateAll: true,
	}).Omit("created_at").Create(&p).Error
	if err != nil {
		dbError(c, err)
		return
	}
	h.Get(c)
}

var resumeTypes = map[string]string{
	".pdf":  "application/pdf",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
}

// UploadResume replaces the user's resume. Multipart field "file"; PDF or DOCX, up to 5 MB.
func (h *ProfileHandler) UploadResume(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxResumeBytes+64<<10)
	fh, err := c.FormFile("file")
	if err != nil {
		badRequest(c, "attach a PDF or DOCX file up to 5 MB in the \"file\" field")
		return
	}
	ext := strings.ToLower(filepath.Ext(fh.Filename))
	contentType, ok := resumeTypes[ext]
	if !ok {
		badRequest(c, "resume must be a PDF or DOCX file")
		return
	}
	if fh.Size > MaxResumeBytes {
		badRequest(c, "resume must be 5 MB or smaller")
		return
	}
	f, err := fh.Open()
	if err != nil {
		badRequest(c, "could not read the file")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxResumeBytes+1))
	if err != nil || len(data) == 0 || len(data) > MaxResumeBytes {
		badRequest(c, "resume must be a non-empty file of 5 MB or smaller")
		return
	}
	// Check the file really is what its extension says.
	if (ext == ".pdf" && !bytes.HasPrefix(data, []byte("%PDF"))) || (ext == ".docx" && !bytes.HasPrefix(data, []byte("PK\x03\x04"))) {
		badRequest(c, fmt.Sprintf("this doesn't look like a valid %s file", strings.ToUpper(ext[1:])))
		return
	}
	name := filepath.Base(fh.Filename)
	if len(name) > 200 {
		name = name[len(name)-200:]
	}
	r := models.Resume{
		UserID: uid(c), FileName: name, ContentType: contentType, Size: len(data), Data: data,
		// Postgres keeps microseconds; the parse matches the row by this time.
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
	}
	if h.Resume.Enabled() {
		r.ParseStatus = models.ResumeParsing
	}
	err = h.DB.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"created_at", "file_name", "content_type", "size", "data",
			"parse_status", "parse_error", "parsed"}),
	}).Create(&r).Error
	if err != nil {
		dbError(c, err)
		return
	}
	h.Resume.StartParse(r.UserID, r.CreatedAt)
	r.Data = nil
	c.JSON(http.StatusOK, gin.H{"resume": r})
}

// ReadResume reads the current resume again (after a failed read).
func (h *ProfileHandler) ReadResume(c *gin.Context) {
	if !h.Resume.Enabled() {
		c.JSON(http.StatusConflict, gin.H{"error": resume.ErrNoAI.Error()})
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var r models.Resume
	if err := db.Omit("data").Where("user_id = ?", uid(c)).First(&r).Error; err != nil {
		dbError(c, err)
		return
	}
	if r.ParseStatus == models.ResumeParsing {
		c.JSON(http.StatusConflict, gin.H{"error": resume.ErrResumeNotReady.Error()})
		return
	}
	if err := db.Model(&r).Updates(map[string]any{"parse_status": models.ResumeParsing, "parse_error": ""}).Error; err != nil {
		dbError(c, err)
		return
	}
	h.Resume.StartParse(r.UserID, r.CreatedAt)
	c.JSON(http.StatusAccepted, gin.H{"resume": r})
}

func (h *ProfileHandler) DownloadResume(c *gin.Context) {
	var r models.Resume
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&r).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", r.FileName))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, r.ContentType, r.Data)
}

func (h *ProfileHandler) DeleteResume(c *gin.Context) {
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.Resume{}).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
