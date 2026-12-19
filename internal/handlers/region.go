package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/region"
)

// TrackCountry remembers the country of the address each signed-in request
// comes from (users.ip_country), so the user's market follows them.
func TrackCountry(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := currentUser(c)
		if cc := region.CountryOfIP(region.ClientIP(c)); cc != "" && cc != u.IPCountry {
			if err := db.WithContext(c.Request.Context()).Model(&models.User{}).Where("id = ?", u.ID).
				Update("ip_country", cc).Error; err == nil {
				u.IPCountry = cc
			}
		}
		c.Next()
	}
}

// RegionOf is the user's market: their profile's country, else their IP's.
func RegionOf(db *gorm.DB, c *gin.Context) (region.Info, error) {
	u := currentUser(c)
	var p models.Profile
	if err := db.WithContext(c.Request.Context()).Select("country").Where("user_id = ?", u.ID).Limit(1).Find(&p).Error; err != nil {
		return region.Info{}, err
	}
	return region.Resolve(p.Country, u.IPCountry), nil
}

// RegionUnavailable answers 403 with code "region_unavailable".
func RegionUnavailable(c *gin.Context, info region.Info) {
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error": "Hunt HQ isn't open in your country yet. It works for job searches in the US and India; you can ask us to open in yours.",
		"code":  "region_unavailable", "country": info.Country,
	})
}

// RequireRegion lets only users in an open market through (adding searches,
// watched companies, buying plans).
func RequireRegion(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		info, err := RegionOf(db, c)
		if err != nil {
			dbError(c, err)
			c.Abort()
			return
		}
		if !region.Open(info.Region) {
			RegionUnavailable(c, info)
			return
		}
		c.Set(regionKey, info)
		c.Next()
	}
}

const regionKey = "hunt.region"

// regionFrom is the market RequireRegion found, or nil.
func regionFrom(c *gin.Context) *region.Info {
	if v, ok := c.Get(regionKey); ok {
		info := v.(region.Info)
		return &info
	}
	return nil
}

// RegionHandler serves the visitor's market and requests to open in more countries.
type RegionHandler struct {
	DB *gorm.DB
}

// Visitor is the market of the visitor's address, for pages shown before
// sign-in (pricing). GET /region (no session)
func (h *RegionHandler) Visitor(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, region.Resolve("", region.CountryOfIP(region.ClientIP(c))))
}

type regionRequestView struct {
	region.Info
	Requested   bool       `json:"requested"`
	RequestedAt *time.Time `json:"requested_at,omitempty"`
}

// Get is the user's market and whether they asked for their country.
// GET /region-request
func (h *RegionHandler) Get(c *gin.Context) {
	info, err := RegionOf(h.DB, c)
	if err != nil {
		dbError(c, err)
		return
	}
	v := regionRequestView{Info: info}
	var r models.RegionRequest
	if h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Limit(1).Find(&r).RowsAffected > 0 {
		v.Requested, v.RequestedAt = true, &r.CreatedAt
	}
	c.JSON(http.StatusOK, v)
}

type regionRequestBody struct {
	Country string `json:"country"` // when the address didn't tell
	Note    string `json:"note"`
}

// Request asks to open Hunt HQ in the user's country. Asking again updates
// the note. POST /region-request
func (h *RegionHandler) Request(c *gin.Context) {
	var body regionRequestBody
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, "invalid body")
		return
	}
	info, err := RegionOf(h.DB, c)
	if err != nil {
		dbError(c, err)
		return
	}
	country := info.Country
	if country == "" || region.Open(info.Region) {
		country = strings.TrimSpace(body.Country)
	}
	if country == "" {
		badRequest(c, "tell us which country you're in")
		return
	}
	r := models.RegionRequest{UserID: uid(c), Country: clip(country, 60), Note: clip(strings.TrimSpace(body.Note), 500)}
	err = h.DB.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}}, DoUpdates: clause.AssignmentColumns([]string{"country", "note"}),
	}).Create(&r).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, regionRequestView{Info: info, Requested: true, RequestedAt: &r.CreatedAt})
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

type regionRequestRow struct {
	ID        uint      `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Email     string    `json:"email"`
	Country   string    `json:"country"`
	Note      string    `json:"note"`
}

type countryCount struct {
	Country string `json:"country"`
	Count   int    `json:"count"`
}

// List is every request, newest first, and a count per country.
// GET /admin/region-requests
func (h *RegionHandler) List(c *gin.Context) {
	db := h.DB.WithContext(c.Request.Context())
	rows := []regionRequestRow{}
	if err := db.Table("region_requests r").Select("r.id, r.created_at, u.email, r.country, r.note").
		Joins("JOIN users u ON u.id = r.user_id").Order("r.id DESC").Limit(500).Scan(&rows).Error; err != nil {
		dbError(c, err)
		return
	}
	counts := []countryCount{}
	if err := db.Model(&models.RegionRequest{}).Select("country, count(*) AS count").Group("country").
		Order("count DESC, country").Scan(&counts).Error; err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"requests": rows, "countries": counts})
}
