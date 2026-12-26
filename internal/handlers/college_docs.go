package handlers

import (
	"errors"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/dsaxena-py/hunt_hq_backend/internal/colleges"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// MaxEssays and MaxRecommenders per student.
const (
	MaxEssays       = 60
	MaxRecommenders = 20
)

// essayList is an essay without its text, for lists.
type essayList struct {
	ID           uint      `json:"id"`
	UpdatedAt    time.Time `json:"updated_at"`
	ProgramID    *uint     `json:"program_id"`
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	Language     string    `json:"language"`
	WordLimit    int       `json:"word_limit"`
	Words        int       `json:"words"`
	ReviewStatus string    `json:"review_status"`
	University   string    `json:"university"`
	Program      string    `json:"program"`
}

func (h *CollegeHandler) essayList(c *gin.Context, where string, args ...any) ([]essayList, error) {
	var essays []models.CollegeEssay
	q := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c))
	if where != "" {
		q = q.Where(where, args...)
	}
	if err := q.Order("updated_at DESC").Find(&essays).Error; err != nil {
		return nil, err
	}
	names, err := h.programNames(c)
	if err != nil {
		return nil, err
	}
	out := []essayList{}
	for _, e := range essays {
		row := essayList{ID: e.ID, UpdatedAt: e.UpdatedAt, ProgramID: e.ProgramID, Kind: e.Kind, Title: e.Title, Language: e.Language,
			WordLimit: e.WordLimit, Words: colleges.WordCount(e.Text), ReviewStatus: e.ReviewStatus}
		if e.ProgramID != nil {
			p := names[*e.ProgramID]
			row.University, row.Program = p.University, p.Program
		}
		out = append(out, row)
	}
	return out, nil
}

// programNames maps the student's programs by id.
func (h *CollegeHandler) programNames(c *gin.Context) (map[uint]models.CollegeProgram, error) {
	var ps []models.CollegeProgram
	err := h.DB.WithContext(c.Request.Context()).Select("id", "university", "program", "level", "deadline").
		Where("user_id = ?", uid(c)).Find(&ps).Error
	out := map[uint]models.CollegeProgram{}
	for _, p := range ps {
		out[p.ID] = p
	}
	return out, err
}

// ownProgram checks that a program id is the student's (nil is fine).
func (h *CollegeHandler) ownProgram(c *gin.Context, id *uint) (*models.CollegeProgram, error) {
	if id == nil || *id == 0 {
		return nil, nil
	}
	var p models.CollegeProgram
	err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&p, *id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, colleges.InputError{Msg: "Choose a program on your shortlist."}
	}
	return &p, err
}

// ListEssays lists the student's essays. GET /college/essays
func (h *CollegeHandler) ListEssays(c *gin.Context) {
	list, err := h.essayList(c, "")
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"essays": list, "can_help": h.Essays.Enabled()})
}

// AddEssay starts a new essay. POST /college/essays
func (h *CollegeHandler) AddEssay(c *gin.Context) {
	var in colleges.EssayFields
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var n int64
	if err := db.Model(&models.CollegeEssay{}).Where("user_id = ?", uid(c)).Count(&n).Error; err != nil {
		dbError(c, err)
		return
	}
	if n >= MaxEssays {
		badRequest(c, "You have the most essays you can keep. Delete one you no longer need.")
		return
	}
	p, err := h.ownProgram(c, in.ProgramID)
	if err != nil {
		collegeError(c, err)
		return
	}
	e := models.CollegeEssay{UserID: uid(c), Facts: []models.EssayFact{}}
	if p != nil {
		e.ProgramID = &p.ID
	}
	in.ProgramID = nil
	if err := colleges.ApplyEssay(&e, in); err != nil {
		collegeError(c, err)
		return
	}
	if err := db.Create(&e).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"essay": e})
}

func (h *CollegeHandler) essay(c *gin.Context) (*models.CollegeEssay, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "invalid id")
		return nil, false
	}
	var e models.CollegeEssay
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&e, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	if h.Essays != nil {
		if err := h.Essays.Fresh(c.Request.Context(), &e); err != nil {
			dbError(c, err)
			return nil, false
		}
	} else {
		e.ReviewStale = e.ReviewStatus == models.EssayReady && e.ReviewedHash != colleges.TextHash(e.Text)
	}
	if e.Facts == nil {
		e.Facts = []models.EssayFact{}
	}
	return &e, true
}

type essayView struct {
	Essay      *models.CollegeEssay `json:"essay"`
	Words      int                  `json:"words"`
	University string               `json:"university"`
	Program    string               `json:"program"`
	// ProfileFacts: what a draft may also use from the College profile.
	ProfileFacts []models.EssayFact `json:"profile_facts"`
	CanHelp      bool               `json:"can_help"`
}

func (h *CollegeHandler) essayView(c *gin.Context, e *models.CollegeEssay) (*essayView, error) {
	v := &essayView{Essay: e, Words: colleges.WordCount(e.Text), CanHelp: h.Essays.Enabled(), ProfileFacts: []models.EssayFact{}}
	if e.ProgramID != nil {
		p, err := h.ownProgram(c, e.ProgramID)
		if err != nil {
			return nil, err
		}
		v.University, v.Program = p.University, p.Program
	}
	prof, err := loadCollegeProfile(h.DB.WithContext(c.Request.Context()), uid(c))
	if err != nil {
		return nil, err
	}
	if f := colleges.ProfileFacts(prof); f != nil {
		v.ProfileFacts = f
	}
	return v, nil
}

// GetEssay is one essay. GET /college/essays/:id
func (h *CollegeHandler) GetEssay(c *gin.Context) {
	e, ok := h.essay(c)
	if !ok {
		return
	}
	v, err := h.essayView(c, e)
	if err != nil {
		collegeError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// essayColumns are the ones the student edits; the AI's results are
// written separately, so a save never overwrites them.
var essayColumns = []string{"program_id", "kind", "title", "language", "prompt", "word_limit", "text", "facts", "updated_at"}

// UpdateEssay saves the student's changes. PATCH /college/essays/:id
func (h *CollegeHandler) UpdateEssay(c *gin.Context) {
	e, ok := h.essay(c)
	if !ok {
		return
	}
	var in colleges.EssayFields
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	if in.ProgramID != nil {
		p, err := h.ownProgram(c, in.ProgramID)
		if err != nil {
			collegeError(c, err)
			return
		}
		e.ProgramID = nil
		if p != nil {
			e.ProgramID = &p.ID
		}
		in.ProgramID = nil
	}
	if err := colleges.ApplyEssay(e, in); err != nil {
		collegeError(c, err)
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Model(e).Select(essayColumns).Updates(e).Error; err != nil {
		dbError(c, err)
		return
	}
	e.ReviewStale = e.ReviewStatus == models.EssayReady && e.ReviewedHash != colleges.TextHash(e.Text)
	v, err := h.essayView(c, e)
	if err != nil {
		collegeError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// DeleteEssay removes an essay. DELETE /college/essays/:id
func (h *CollegeHandler) DeleteEssay(c *gin.Context) {
	e, ok := h.essay(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Delete(e).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *CollegeHandler) essayInput(c *gin.Context, e *models.CollegeEssay) (colleges.EssayInput, error) {
	in := colleges.EssayInput{Kind: e.Kind, Language: e.Language, Prompt: e.Prompt, Text: e.Text, WordLimit: e.WordLimit,
		Facts: append([]models.EssayFact{}, e.Facts...)}
	if e.ProgramID != nil {
		p, err := h.ownProgram(c, e.ProgramID)
		if err != nil {
			return in, err
		}
		in.University, in.Program, in.Level = p.University, p.Program, p.Level
	}
	prof, err := loadCollegeProfile(h.DB.WithContext(c.Request.Context()), uid(c))
	if err != nil {
		return in, err
	}
	in.Facts = append(in.Facts, colleges.ProfileFacts(prof)...)
	return in, nil
}

func (h *CollegeHandler) essayJob(c *gin.Context, review bool) {
	e, ok := h.essay(c)
	if !ok {
		return
	}
	if !h.Essays.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Essay help isn't available right now."})
		return
	}
	in, err := h.essayInput(c, e)
	if err != nil {
		collegeError(c, err)
		return
	}
	if review {
		err = h.Essays.StartReview(c.Request.Context(), uid(c), e, in)
	} else {
		err = h.Essays.StartDraft(c.Request.Context(), uid(c), e, in)
	}
	if err != nil {
		collegeError(c, err)
		return
	}
	v, err := h.essayView(c, e)
	if err != nil {
		collegeError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, v)
}

// ReviewEssay starts a review of the current text. POST /college/essays/:id/review
func (h *CollegeHandler) ReviewEssay(c *gin.Context) { h.essayJob(c, true) }

// DraftEssay starts a first draft from the facts. POST /college/essays/:id/draft
func (h *CollegeHandler) DraftEssay(c *gin.Context) { h.essayJob(c, false) }

// --- Recommendation letters ---

type recommenderInput struct {
	Name         *string `json:"name"`
	Email        *string `json:"email"`
	Title        *string `json:"title"`
	Organization *string `json:"organization"`
	Relation     *string `json:"relation"`
	Notes        *string `json:"notes"`
}

func applyRecommender(r *models.Recommender, in recommenderInput) error {
	set := func(dst *string, v *string, max int, what string) error {
		if v == nil {
			return nil
		}
		t := strings.TrimSpace(*v)
		if len([]rune(t)) > max {
			return colleges.InputError{Msg: what + " is too long."}
		}
		*dst = t
		return nil
	}
	for _, f := range []struct {
		dst  *string
		v    *string
		max  int
		what string
	}{{&r.Name, in.Name, 200, "The name"}, {&r.Email, in.Email, 254, "The email"}, {&r.Title, in.Title, 200, "The title"},
		{&r.Organization, in.Organization, 200, "The organization"}, {&r.Notes, in.Notes, 5000, "The notes"}} {
		if err := set(f.dst, f.v, f.max, f.what); err != nil {
			return err
		}
	}
	if in.Relation != nil {
		if *in.Relation != "" && !slices.Contains(models.RecommenderRelations, *in.Relation) {
			return colleges.InputError{Msg: "Choose how you know them."}
		}
		r.Relation = *in.Relation
	}
	if r.Name == "" {
		return colleges.InputError{Msg: "Add their name."}
	}
	if r.Email != "" {
		if a, err := mail.ParseAddress(r.Email); err != nil || a.Address != r.Email {
			return colleges.InputError{Msg: "That email address doesn't look right."}
		}
	}
	return nil
}

// Letters lists recommenders with their letters. GET /college/letters
func (h *CollegeHandler) Letters(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	var rs []models.Recommender
	if err := db.Where("user_id = ?", uid(c)).Order("created_at").Find(&rs).Error; err != nil {
		dbError(c, err)
		return
	}
	var letters []models.LetterRequest
	if err := db.Where("user_id = ?", uid(c)).Order("created_at").Find(&letters).Error; err != nil {
		dbError(c, err)
		return
	}
	names, err := h.programNames(c)
	if err != nil {
		dbError(c, err)
		return
	}
	for i := range rs {
		rs[i].Letters = []models.LetterRequest{}
		for _, l := range letters {
			if l.RecommenderID == rs[i].ID {
				rs[i].Letters = append(rs[i].Letters, withProgram(l, names))
			}
		}
	}
	if rs == nil {
		rs = []models.Recommender{}
	}
	c.JSON(http.StatusOK, gin.H{"recommenders": rs})
}

func withProgram(l models.LetterRequest, names map[uint]models.CollegeProgram) models.LetterRequest {
	p := names[l.ProgramID]
	l.University, l.Program, l.Deadline = p.University, p.Program, p.Deadline
	return l
}

// AddRecommender adds someone who may write a letter. POST /college/recommenders
func (h *CollegeHandler) AddRecommender(c *gin.Context) {
	var in recommenderInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var n int64
	if err := db.Model(&models.Recommender{}).Where("user_id = ?", uid(c)).Count(&n).Error; err != nil {
		dbError(c, err)
		return
	}
	if n >= MaxRecommenders {
		badRequest(c, "You can keep up to 20 recommenders.")
		return
	}
	r := models.Recommender{UserID: uid(c)}
	if err := applyRecommender(&r, in); err != nil {
		collegeError(c, err)
		return
	}
	if err := db.Create(&r).Error; err != nil {
		dbError(c, err)
		return
	}
	r.Letters = []models.LetterRequest{}
	c.JSON(http.StatusCreated, gin.H{"recommender": r})
}

func (h *CollegeHandler) recommender(c *gin.Context) (*models.Recommender, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "invalid id")
		return nil, false
	}
	var r models.Recommender
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&r, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &r, true
}

// UpdateRecommender changes their details. PATCH /college/recommenders/:id
func (h *CollegeHandler) UpdateRecommender(c *gin.Context) {
	r, ok := h.recommender(c)
	if !ok {
		return
	}
	var in recommenderInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	if err := applyRecommender(r, in); err != nil {
		collegeError(c, err)
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Model(r).
		Select("name", "email", "title", "organization", "relation", "notes", "updated_at").Updates(r).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"recommender": r})
}

// DeleteRecommender removes them and their letters. DELETE /college/recommenders/:id
func (h *CollegeHandler) DeleteRecommender(c *gin.Context) {
	r, ok := h.recommender(c)
	if !ok {
		return
	}
	err := h.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ? AND recommender_id = ?", uid(c), r.ID).Delete(&models.LetterRequest{}).Error; err != nil {
			return err
		}
		return tx.Delete(r).Error
	})
	if err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type letterInput struct {
	RecommenderID uint    `json:"recommender_id"`
	ProgramID     uint    `json:"program_id"`
	Status        *string `json:"status"`
	Due           *string `json:"due"`
	Notes         *string `json:"notes"`
}

func applyLetter(l *models.LetterRequest, in letterInput) error {
	if in.Status != nil && *in.Status != l.Status {
		if !slices.Contains(models.LetterStatuses, *in.Status) {
			return colleges.InputError{Msg: "Choose a valid status."}
		}
		now := time.Now()
		l.Status, l.StatusAt = *in.Status, &now
	}
	if in.Due != nil {
		d, err := colleges.Date(*in.Due, "The due date")
		if err != nil {
			return err
		}
		l.Due = d
	}
	if in.Notes != nil {
		n := strings.TrimSpace(*in.Notes)
		if len([]rune(n)) > 2000 {
			return colleges.InputError{Msg: "The notes are too long."}
		}
		l.Notes = n
	}
	return nil
}

// AddLetter asks a recommender for a program. POST /college/letters
func (h *CollegeHandler) AddLetter(c *gin.Context) {
	var in letterInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var r models.Recommender
	if err := db.Where("user_id = ?", uid(c)).First(&r, in.RecommenderID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			badRequest(c, "Choose one of your recommenders.")
			return
		}
		dbError(c, err)
		return
	}
	p, err := h.ownProgram(c, &in.ProgramID)
	if err != nil || p == nil {
		if err == nil {
			err = colleges.InputError{Msg: "Choose a program on your shortlist."}
		}
		collegeError(c, err)
		return
	}
	now := time.Now()
	l := models.LetterRequest{UserID: uid(c), RecommenderID: r.ID, ProgramID: p.ID, Status: models.LetterToAsk, StatusAt: &now}
	if err := applyLetter(&l, in); err != nil {
		collegeError(c, err)
		return
	}
	res := db.Where("recommender_id = ? AND program_id = ?", r.ID, p.ID).FirstOrCreate(&l)
	if res.Error != nil {
		dbError(c, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		badRequest(c, r.Name+" is already on "+p.University+"'s letters.")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"letter": withProgram(l, map[uint]models.CollegeProgram{p.ID: *p})})
}

func (h *CollegeHandler) letter(c *gin.Context) (*models.LetterRequest, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		badRequest(c, "invalid id")
		return nil, false
	}
	var l models.LetterRequest
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).First(&l, id).Error; err != nil {
		dbError(c, err)
		return nil, false
	}
	return &l, true
}

// UpdateLetter changes a letter's status, due date or notes. PATCH /college/letters/:id
func (h *CollegeHandler) UpdateLetter(c *gin.Context) {
	l, ok := h.letter(c)
	if !ok {
		return
	}
	var in letterInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, "invalid body")
		return
	}
	if err := applyLetter(l, in); err != nil {
		collegeError(c, err)
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Model(l).Select("status", "status_at", "due", "notes", "updated_at").Updates(l).Error; err != nil {
		dbError(c, err)
		return
	}
	names, err := h.programNames(c)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"letter": withProgram(*l, names)})
}

// DeleteLetter removes a letter. DELETE /college/letters/:id
func (h *CollegeHandler) DeleteLetter(c *gin.Context) {
	l, ok := h.letter(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Delete(l).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// programDocs are the essays and letters for one program (on its page).
func (h *CollegeHandler) programDocs(c *gin.Context, programID uint) ([]essayList, []gin.H, error) {
	essays, err := h.essayList(c, "program_id = ?", programID)
	if err != nil {
		return nil, nil, err
	}
	var rows []struct {
		models.LetterRequest
		Name string
	}
	err = h.DB.WithContext(c.Request.Context()).Model(&models.LetterRequest{}).
		Select("letter_requests.*, recommenders.name AS name").
		Joins("JOIN recommenders ON recommenders.id = letter_requests.recommender_id").
		Where("letter_requests.user_id = ? AND letter_requests.program_id = ?", uid(c), programID).
		Order("letter_requests.created_at").Scan(&rows).Error
	letters := []gin.H{}
	for _, r := range rows {
		letters = append(letters, gin.H{"id": r.ID, "recommender_id": r.RecommenderID, "name": r.Name, "status": r.Status, "due": r.Due})
	}
	return essays, letters, err
}
