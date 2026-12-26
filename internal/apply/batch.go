package apply

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"github.com/dsaxena-py/hunt_hq_backend/internal/usage"
)

// The morning run can go through a batch API, at half price, when the
// writer has one (Claude's had; DeepSeek's chat API has none).
// Drafts are saved with status "preparing" and the batch's ID, so a restart
// loses nothing; CheckBatches finishes them when the batch ends. If a batch
// can't be sent or a request in it fails, that application is written the
// usual way instead, so nobody misses a morning.

// batchGiveUp is how long to wait on a batch the API can't report on before
// writing its applications the usual way. Batches end within 24 hours.
const batchGiveUp = 26 * time.Hour

func batchItemID(jobID uint) string { return fmt.Sprintf("job-%d", jobID) }

func (s *Service) prepareBatched(ctx context.Context, bw BatchWriter, userID uint, jobs []models.Job) {
	applicant, err := s.loadApplicant(ctx, userID)
	if err != nil {
		for _, j := range jobs {
			s.fail(ctx, userID, j.ID, err)
		}
		return
	}
	type pending struct {
		app *models.Application
		in  WriteInput
	}
	var items []BatchItem
	var drafts []pending
	for _, j := range jobs {
		app, in, err := s.draft(ctx, applicant, j)
		if err != nil {
			log.Printf("prepare job %d for user %d: %v", j.ID, userID, err)
			s.fail(ctx, userID, j.ID, err)
			continue
		}
		if in == nil {
			// Nothing for the AI to write.
			s.finish(app, nil)
			s.complete(ctx, app)
			continue
		}
		items = append(items, BatchItem{ID: batchItemID(j.ID), In: *in})
		drafts = append(drafts, pending{app, *in})
	}
	if len(items) == 0 {
		return
	}
	batchID, err := bw.SubmitBatch(ctx, items)
	if err != nil {
		log.Printf("prepare for user %d: batch not sent (%v); writing %d applications now", userID, err, len(drafts))
		wctx := usage.For(ctx, userID, usage.Application)
		for _, d := range drafts {
			out, err := s.Writer.Write(wctx, d.in)
			if err != nil {
				log.Printf("prepare job %d for user %d: %v", d.app.JobID, userID, err)
				s.fail(ctx, userID, d.app.JobID, err)
				continue
			}
			s.finish(d.app, out)
			s.complete(ctx, d.app)
		}
		return
	}
	for _, d := range drafts {
		err := s.DB.WithContext(ctx).Model(&models.Application{}).
			Where("user_id = ? AND job_id = ?", userID, d.app.JobID).
			Updates(map[string]any{
				"status": models.AppPreparing, "ats": d.app.ATS, "apply_link": d.app.ApplyLink,
				"answers": d.app.Answers, "cover_letter": "", "questions_complete": d.app.QuestionsComplete,
				"error": "", "batch_id": batchID,
			}).Error
		if err != nil {
			log.Printf("prepare: save draft for job %d: %v", d.app.JobID, err)
		}
	}
	log.Printf("prepare for user %d: %d applications sent to batch %s", userID, len(drafts), batchID)
}

// CheckBatches finishes the applications of every batch that has ended.
func (s *Service) CheckBatches(ctx context.Context) {
	bw, ok := s.Writer.(BatchWriter)
	if !ok {
		// Batches sent before the writer changed (to one without a batch
		// API) never come back here: write those applications directly.
		s.rewriteBatched(ctx)
		return
	}
	var ids []string
	if err := s.DB.WithContext(ctx).Model(&models.Application{}).
		Where("status = ? AND batch_id <> ''", models.AppPreparing).
		Distinct("batch_id").Pluck("batch_id", &ids).Error; err != nil {
		log.Printf("check batches: %v", err)
		return
	}
	for _, id := range ids {
		var apps []models.Application
		if err := s.DB.WithContext(ctx).Where("status = ? AND batch_id = ?", models.AppPreparing, id).Find(&apps).Error; err != nil {
			log.Printf("check batch %s: %v", id, err)
			continue
		}
		byItem := map[string]*models.Application{}
		oldest := time.Now()
		for i := range apps {
			byItem[batchItemID(apps[i].JobID)] = &apps[i]
			if apps[i].UpdatedAt.Before(oldest) {
				oldest = apps[i].UpdatedAt
			}
		}
		done, results, err := bw.BatchResults(ctx, id, func(item string) uint {
			if a := byItem[item]; a != nil {
				return a.UserID
			}
			return 0
		})
		if err != nil {
			log.Printf("check batch %s: %v", id, err)
			if time.Since(oldest) < batchGiveUp {
				continue
			}
			done, results = true, nil // write them the usual way
		}
		if !done {
			continue
		}
		for item, app := range byItem {
			r, ok := results[item]
			if ok && r.Err == nil {
				s.finish(app, r.Out)
				s.complete(ctx, app)
				continue
			}
			if ok {
				log.Printf("batch %s, job %d: %v; writing it now", id, app.JobID, r.Err)
			}
			s.prepareNow(ctx, app.UserID, app.JobID)
		}
		log.Printf("batch %s: finished %d applications", id, len(byItem))
	}
}

// rewriteBatched writes applications still waiting on a batch directly.
func (s *Service) rewriteBatched(ctx context.Context) {
	var apps []models.Application
	if err := s.DB.WithContext(ctx).Where("status = ? AND batch_id <> ''", models.AppPreparing).Find(&apps).Error; err != nil {
		log.Printf("check batches: %v", err)
		return
	}
	for _, a := range apps {
		s.prepareNow(ctx, a.UserID, a.JobID)
	}
}

// prepareNow writes one application the usual way (not in a batch).
func (s *Service) prepareNow(ctx context.Context, userID, jobID uint) {
	var j models.Job
	if err := s.DB.WithContext(ctx).Where("user_id = ?", userID).First(&j, jobID).Error; err != nil {
		s.fail(ctx, userID, jobID, err)
		return
	}
	applicant, err := s.loadApplicant(ctx, userID)
	if err != nil {
		s.fail(ctx, userID, jobID, err)
		return
	}
	app, err := s.prepare(ctx, applicant, j)
	if err != nil {
		log.Printf("prepare job %d for user %d: %v", jobID, userID, err)
		s.fail(ctx, userID, jobID, err)
		return
	}
	s.complete(ctx, app)
}

// BatchLoop checks for finished batches every interval until ctx ends.
func (s *Service) BatchLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.CheckBatches(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
