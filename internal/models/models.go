package models

// All returns every model that should be auto-migrated.
// Add new models here as they are created.
func All() []any {
	return []any{
		&Job{},
		&SearchQuery{},
		&WorkdayCompany{},
		&FetchRun{},
		&User{},
		&Session{},
		&PasswordReset{},
		&Profile{},
		&Resume{},
		&Application{},
		&ResumeReview{},
		&TrialExtensionRequest{},
		&SponsorEmployer{},
		&WatchedCompany{},
		&Alert{},
		&InterviewPrep{},
		&ClaudeUsage{},
		&ExpiredJob{},
		&Posting{},
		&PoolQuery{},
		&PostingHit{},
		&JSearchUsage{},
		&QuotaUse{},
		&Payment{},
		&PromoCode{},
		&PromoRedemption{},
		&RegionRequest{},
		&HiddenCompany{},
		&SavedAnswer{},
		&OPTPlan{},
		&H1BWage{},
		&MockInterview{},
		&BoardOpening{},
		&BoardCheck{},
		&Offer{},
		&Avatar{},
	}
}
