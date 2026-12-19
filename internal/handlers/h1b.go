package handlers

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/visa"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// H1BHandler serves lookups of employers' H-1B filings and pay, from the
// Department of Labor's LCA data (cmd/import-lca).
type H1BHandler struct {
	DB *gorm.DB
}

func (h *H1BHandler) loaded(c *gin.Context) (bool, bool) {
	var n int64
	if err := h.DB.WithContext(c.Request.Context()).Model(&models.H1BWage{}).Limit(1).Count(&n).Error; err != nil {
		dbError(c, err)
		return false, false
	}
	return n > 0, true
}

type h1bEmployer struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	FiscalYear string `json:"fiscal_year"`
	Filings    int    `json:"filings"`
}

// Employers finds employers by name. GET /h1b/employers?q=
func (h *H1BHandler) Employers(c *gin.Context) {
	loaded, ok := h.loaded(c)
	if !ok {
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	out := []h1bEmployer{}
	if utf8.RuneCountInString(q) < 2 || utf8.RuneCountInString(q) > 100 {
		c.JSON(http.StatusOK, gin.H{"loaded": loaded, "employers": out})
		return
	}
	key := visa.Key(q)
	var rows []models.SponsorEmployer
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	err := h.DB.WithContext(c.Request.Context()).
		Where("name ILIKE ? OR name_key = ? OR name_key LIKE ?", like, key, strings.NewReplacer("%", "", "_", "").Replace(key)+"%").
		Order("filings DESC").Limit(8).Find(&rows).Error
	if err != nil {
		dbError(c, err)
		return
	}
	for _, r := range rows {
		out = append(out, h1bEmployer{Key: r.NameKey, Name: r.Name, FiscalYear: r.FiscalYear, Filings: r.Filings})
	}
	c.JSON(http.StatusOK, gin.H{"loaded": loaded, "employers": out})
}

// Wages returns an employer's H-1B pay by title, optionally for titles like
// one. GET /h1b/wages?key=&title=
func (h *H1BHandler) Wages(c *gin.Context) {
	key := c.Query("key")
	title := strings.TrimSpace(c.Query("title"))
	if key == "" || len(key) > 200 || utf8.RuneCountInString(title) > 120 {
		badRequest(c, "pick an employer")
		return
	}
	var emp models.SponsorEmployer
	if err := h.DB.WithContext(c.Request.Context()).Where("name_key = ?", key).First(&emp).Error; err != nil {
		dbError(c, err)
		return
	}
	n := 15
	if title != "" {
		n = 10
	}
	titles, all, err := visa.Wages(c.Request.Context(), h.DB, key, title, n)
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"employer": h1bEmployer{Key: emp.NameKey, Name: emp.Name, FiscalYear: emp.FiscalYear, Filings: emp.Filings},
		"titles":   titles,
		"all":      all,
	})
}
