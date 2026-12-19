package handlers

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// userKey is where the auth middleware stores the signed-in user.
const userKey = "user"

// SetUser stores the signed-in user on the request (used by the auth middleware).
func SetUser(c *gin.Context, u *models.User) { c.Set(userKey, u) }

// currentUser returns the signed-in user. Routes using it must be behind the
// auth middleware.
func currentUser(c *gin.Context) *models.User {
	return c.MustGet(userKey).(*models.User)
}

// CurrentUser is the signed-in user (for middleware outside this package).
func CurrentUser(c *gin.Context) *models.User { return currentUser(c) }

func uid(c *gin.Context) uint { return currentUser(c).ID }

func idParam(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return 0, false
	}
	return uint(id), true
}

// dbError writes a 404 for missing records and a 500 otherwise.
func dbError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	c.Error(err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
}

func badRequest(c *gin.Context, msg string) {
	c.JSON(http.StatusBadRequest, gin.H{"error": msg})
}

func queryInt(c *gin.Context, key string, def, max int) int {
	v, err := strconv.Atoi(c.Query(key))
	if err != nil || v < 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

// PlanLimit answers 402 when the user's plan doesn't allow an action (or
// its allowance is used up). The dashboard links code plan_limit to the
// Plans page.
func PlanLimit(c *gin.Context, msg string) {
	c.AbortWithStatusJSON(http.StatusPaymentRequired, gin.H{"error": msg, "code": "plan_limit"})
}

func conflict(c *gin.Context, msg string) {
	c.JSON(http.StatusConflict, gin.H{"error": msg})
}
