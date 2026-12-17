package router

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/gin-gonic/gin"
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

// TrialEndedMessage is shown when a paused action is tried after the trial.
const TrialEndedMessage = "Your free trial has ended, so this is paused. You can ask for more time from the notice at the top of Hunt HQ."

// requireTrial pauses actions that fetch jobs, call Claude or send
// applications once the user's free trial has ended (402 Payment Required).
// Everything else (viewing, editing, downloading) keeps working.
func requireTrial(c *gin.Context) {
	if !handlers.CurrentUser(c).TrialAt(time.Now()).Active {
		c.AbortWithStatusJSON(http.StatusPaymentRequired, gin.H{"error": TrialEndedMessage, "code": "trial_ended"})
		return
	}
	c.Next()
}
