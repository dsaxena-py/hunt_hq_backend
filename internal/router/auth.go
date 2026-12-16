package router

import (
	"errors"
	"net/http"

	"github.com/dsaxena-py/hunt_hq_backend/internal/auth"
	"github.com/dsaxena-py/hunt_hq_backend/internal/handlers"
	"github.com/gin-gonic/gin"
)

// requireUser rejects requests without a valid session token and stores the
// signed-in user on the request.
func requireUser(svc *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, err := svc.Authenticate(c.Request.Context(), handlers.BearerToken(c))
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
