package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/apply"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AnswersHandler serves the answer bank: the user's own answers to
// application questions, used before Claude on later applications.
type AnswersHandler struct {
	DB *gorm.DB
}

const (
	maxQuestionLen = 300
	maxAnswerLen   = 5000
)

type answerBody struct {
	Question *string `json:"question"`
	Answer   *string `json:"answer"`
}

// check trims a question and an answer and returns an error message.
func checkAnswer(question, answer string) (string, string, string) {
	question, answer = strings.TrimSpace(question), strings.TrimSpace(answer)
	switch {
	case apply.QuestionKey(question) == "":
		return "", "", "write the question"
	case answer == "":
		return "", "", "write your answer"
	case utf8.RuneCountInString(question) > maxQuestionLen:
		return "", "", fmt.Sprintf("keep the question under %d characters", maxQuestionLen)
	case utf8.RuneCountInString(answer) > maxAnswerLen:
		return "", "", fmt.Sprintf("keep the answer under %d characters", maxAnswerLen)
	case apply.IsSensitive(question):
		return "", "", "self-identification questions are answered from your profile, not the answer bank"
	}
	return question, answer, ""
}

// List returns the bank, most recently changed first. GET /answers
func (h *AnswersHandler) List(c *gin.Context) {
	out := []models.SavedAnswer{}
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Order("updated_at DESC").Find(&out).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"answers": out, "max": apply.MaxSavedAnswers})
}

// Save adds an answer, or replaces the answer to the same question.
// POST /answers {"question", "answer"}
func (h *AnswersHandler) Save(c *gin.Context) {
	var body answerBody
	if err := c.ShouldBindJSON(&body); err != nil || body.Question == nil || body.Answer == nil {
		badRequest(c, "send a question and an answer")
		return
	}
	q, a, msg := checkAnswer(*body.Question, *body.Answer)
	if msg != "" {
		badRequest(c, msg)
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	key := apply.QuestionKey(q)
	var n int64
	if err := db.Model(&models.SavedAnswer{}).Where("user_id = ? AND key <> ?", uid(c), key).Count(&n).Error; err != nil {
		dbError(c, err)
		return
	}
	if n >= apply.MaxSavedAnswers {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("Your answer bank holds up to %d answers. Remove one to add another.", apply.MaxSavedAnswers)})
		return
	}
	row := models.SavedAnswer{UserID: uid(c), Question: q, Answer: a, Key: key}
	err := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"question", "answer", "updated_at"}),
	}).Create(&row).Error
	if err != nil {
		dbError(c, err)
		return
	}
	if err := db.Where("user_id = ? AND key = ?", uid(c), key).First(&row).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, row)
}

// Update edits a saved answer. PATCH /answers/:id {"question"?, "answer"?}
func (h *AnswersHandler) Update(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	var body answerBody
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	db := h.DB.WithContext(c.Request.Context())
	var row models.SavedAnswer
	if err := db.Where("user_id = ?", uid(c)).First(&row, id).Error; err != nil {
		dbError(c, err)
		return
	}
	q, a := row.Question, row.Answer
	if body.Question != nil {
		q = *body.Question
	}
	if body.Answer != nil {
		a = *body.Answer
	}
	q, a, msg := checkAnswer(q, a)
	if msg != "" {
		badRequest(c, msg)
		return
	}
	err := db.Model(&row).Updates(map[string]any{"question": q, "answer": a, "key": apply.QuestionKey(q)}).Error
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) || strings.Contains(err.Error(), "idx_saved_answer_user_key") {
			c.JSON(http.StatusConflict, gin.H{"error": "You already have an answer for that question."})
			return
		}
		dbError(c, err)
		return
	}
	db.First(&row, row.ID)
	c.JSON(http.StatusOK, row)
}

// Delete removes a saved answer. DELETE /answers/:id
func (h *AnswersHandler) Delete(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		return
	}
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.SavedAnswer{}, id).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
