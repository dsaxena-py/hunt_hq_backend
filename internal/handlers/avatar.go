package handlers

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png" // PNG uploads
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

const (
	// MaxAvatarBytes is the largest profile picture upload accepted.
	MaxAvatarBytes = 5 << 20
	// maxAvatarInput is the largest width or height decoded, so a small file
	// can't claim a huge image and use up memory.
	maxAvatarInput = 6000
	// AvatarSize is the largest side of the stored picture.
	AvatarSize = 256
)

// Avatar errors are sentences shown to the user as they are.
var (
	errBadAvatar  = errors.New("Upload a JPEG or PNG image.")
	errHugeAvatar = errors.New("That image is too large: use one under 6000 pixels on each side.")
)

// avatarAt is when the user's picture last changed (Unix ms), 0 without one.
func avatarAt(db *gorm.DB, userID uint) (int64, error) {
	var a models.Avatar
	err := db.Select("updated_at").Where("user_id = ?", userID).Take(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return a.UpdatedAt.UnixMilli(), nil
}

// MakeAvatar decodes a JPEG or PNG, crops it to a centered square, shrinks
// it to at most AvatarSize and encodes it again as JPEG. Re-encoding drops
// everything but the pixels (EXIF, location) and anything that isn't an image.
func MakeAvatar(data []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		return nil, errBadAvatar
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxAvatarInput || cfg.Height > maxAvatarInput {
		return nil, errHugeAvatar
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errBadAvatar
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x0 := b.Min.X + (b.Dx()-side)/2
	y0 := b.Min.Y + (b.Dy()-side)/2
	out := min(side, AvatarSize)

	// Flatten onto white (PNG transparency), then shrink by averaging the
	// source pixels that fall into each output pixel.
	flat := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), src, image.Pt(x0, y0), draw.Over)
	dst := image.NewRGBA(image.Rect(0, 0, out, out))
	for y := range out {
		sy0, sy1 := y*side/out, max((y+1)*side/out, y*side/out+1)
		for x := range out {
			sx0, sx1 := x*side/out, max((x+1)*side/out, x*side/out+1)
			var r, g, bl, n uint32
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					i := flat.PixOffset(sx, sy)
					r += uint32(flat.Pix[i])
					g += uint32(flat.Pix[i+1])
					bl += uint32(flat.Pix[i+2])
					n++
				}
			}
			j := dst.PixOffset(x, y)
			dst.Pix[j], dst.Pix[j+1], dst.Pix[j+2], dst.Pix[j+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 88}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// PutAvatar sets the profile picture from a multipart "file".
// PUT /profile/avatar
func (h *ProfileHandler) PutAvatar(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, MaxAvatarBytes+1<<20)
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Choose an image to upload."})
		return
	}
	if fh.Size > MaxAvatarBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That image is over 5 MB."})
		return
	}
	f, err := fh.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Couldn't read that image."})
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxAvatarBytes+1))
	if err != nil || len(raw) > MaxAvatarBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Couldn't read that image."})
		return
	}
	data, err := MakeAvatar(raw)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	a := models.Avatar{UserID: uid(c), Data: data, UpdatedAt: time.Now()}
	err = h.DB.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"data", "updated_at"}),
	}).Create(&a).Error
	if err != nil {
		dbError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"avatar_at": a.UpdatedAt.UnixMilli()})
}

// GetAvatar returns the profile picture (JPEG), 404 without one.
// GET /profile/avatar
func (h *ProfileHandler) GetAvatar(c *gin.Context) {
	var a models.Avatar
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Take(&a).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=86400")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/jpeg", a.Data)
}

// DeleteAvatar removes the profile picture. DELETE /profile/avatar
func (h *ProfileHandler) DeleteAvatar(c *gin.Context) {
	if err := h.DB.WithContext(c.Request.Context()).Where("user_id = ?", uid(c)).Delete(&models.Avatar{}).Error; err != nil {
		dbError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
