package router

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/plans"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// requireUser rejects requests without a valid session token and stores the
// signed-in user on the request.
func requireUser(svc *auth.Service) gin.HandlerFunc {
	return requireToken(svc.Authenticate)
}

// requireExtension is requireUser for the browser extension's token.
func requireExtension(svc *auth.Service) gin.HandlerFunc {
	return requireToken(svc.AuthenticateExtension)
}

func requireToken(authenticate func(context.Context, string) (*models.User, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, err := authenticate(c.Request.Context(), handlers.BearerToken(c))
		if errors.Is(err, auth.ErrInvalidSession) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "sign in required"})
			return
		}
		if err != nil {
			c.Error(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		handlers.SetUser(c, user)
		c.Next()
	}
}

// The middleware below enforces the user's plan (internal/plans): Free,
// the free trial, Starter or Pro. Over a limit they answer 402 with code
// plan_limit. Viewing, editing and downloading always work.

// quota lets the request use one of the plan's counted kind (a resume
// check, an interview prep, a resume read). A request that fails gives it
// back.
func quota(db *gorm.DB, kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		id, p, err := plans.Take(ctx, db, *handlers.CurrentUser(c), kind, time.Now())
		if err != nil {
			c.Error(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if id == 0 {
			handlers.PlanLimit(c, p.UsedUpMessage(kind))
			return
		}
		c.Next()
		if c.Writer.Status() >= 400 {
			if err := plans.Release(context.WithoutCancel(ctx), db, id); err != nil {
				c.Error(err)
			}
		}
	}
}

// canApply allows sending applications only on plans that include them.
// How many can be prepared is checked by the apply service.
func canApply(c *gin.Context) {
	p := plans.Of(*handlers.CurrentUser(c), time.Now())
	if p.Limits.Applications == 0 {
		handlers.PlanLimit(c, p.ApplicationsMessage())
		return
	}
	c.Next()
}

// underLimit allows adding one more of model (searches, watched companies)
// while the user has fewer than the plan allows.
func underLimit(db *gorm.DB, model any, limit func(plans.Limits) int, one, many string) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := handlers.CurrentUser(c)
		p := plans.Of(*u, time.Now())
		var n int64
		if err := db.WithContext(c.Request.Context()).Model(model).Where("user_id = ?", u.ID).Count(&n).Error; err != nil {
			c.Error(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if l := limit(p.Limits); int(n) >= l {
			handlers.PlanLimit(c, p.CountMessage(l, one, many))
			return
		}
		c.Next()
	}
}

// underCollegeLimit allows shortlisting one more program while the user has
// fewer than their College plan allows.
func underCollegeLimit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := handlers.CurrentUser(c)
		p := plans.CollegeOf(*u, time.Now())
		var n int64
		if err := db.WithContext(c.Request.Context()).Model(&models.CollegeProgram{}).Where("user_id = ?", u.ID).Count(&n).Error; err != nil {
			c.Error(err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if l := p.College.Programs; int(n) >= l {
			handlers.PlanLimit(c, p.CountMessage(l, "program on the shortlist", "programs on the shortlist"))
			return
		}
		c.Next()
	}
}
