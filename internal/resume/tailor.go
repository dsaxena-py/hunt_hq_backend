package resume

import (
	"fmt"
	"strings"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func cleanList(in []string, max int) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.Join(strings.Fields(v), " ")
		if v == "" || seen[norm(v)] {
			continue
		}
		seen[norm(v)] = true
		out = append(out, v)
		if len(out) == max {
			break
		}
	}
	return out
}

// clean tidies a parsed resume: trims text and drops empty entries, so the
// rest of the code can rely on non-nil slices.
func clean(d models.ResumeDoc) models.ResumeDoc {
	d.Links = cleanList(d.Links, 10)
	d.Skills = cleanList(d.Skills, 200)
	d.Certifications = cleanList(d.Certifications, 50)
	exp := []models.ResumeRole{}
	for _, r := range d.Experience {
		r.Bullets = cleanList(r.Bullets, 50)
		if r.Title != "" || r.Company != "" {
			exp = append(exp, r)
		}
	}
	d.Experience = exp
	edu := []models.ResumeSchool{}
	for _, e := range d.Education {
		e.Details = cleanList(e.Details, 20)
		if e.School != "" || e.Degree != "" {
			edu = append(edu, e)
		}
	}
	d.Education = edu
	prj := []models.ResumeProject{}
	for _, p := range d.Projects {
		p.Bullets = cleanList(p.Bullets, 20)
		if p.Name != "" {
			prj = append(prj, p)
		}
	}
	d.Projects = prj
	return d
}

// Sanitize checks the AI's review against the resume: drops edits that point
// at bullets that don't exist or don't match, drops "missing" skills the
// resume already lists, gives each edit a stable id, and caps list sizes.
func Sanitize(a *models.ReviewAnalysis, d models.ResumeDoc) {
	a.Score = max(0, min(100, a.Score))
	a.Matched = cleanList(a.Matched, 30)
	a.Tips = cleanList(a.Tips, 4)

	have := map[string]bool{}
	for _, s := range d.Skills {
		have[norm(s)] = true
	}
	missing := []models.MissingSkill{}
	seen := map[string]bool{}
	for _, m := range a.Missing {
		m.Skill = strings.Join(strings.Fields(m.Skill), " ")
		k := norm(m.Skill)
		if k == "" || have[k] || seen[k] || len(m.Skill) > 60 {
			continue
		}
		seen[k] = true
		if m.Importance != "required" {
			m.Importance = "preferred"
		}
		missing = append(missing, m)
		if len(missing) == 12 {
			break
		}
	}
	a.Missing = missing

	// One rank per resume skill, in resume order and spelling. Skills the AI
	// left out count as medium; skills not on the resume are dropped.
	ranks := map[string]models.SkillRank{}
	for _, r := range a.SkillRanks {
		k := norm(r.Skill)
		if _, dup := ranks[k]; dup || !have[k] {
			continue
		}
		if r.Relevance != "high" && r.Relevance != "low" {
			r.Relevance = "medium"
		}
		r.Reason = strings.TrimSpace(r.Reason)
		ranks[k] = r
	}
	a.SkillRanks = make([]models.SkillRank, 0, len(d.Skills))
	for _, s := range d.Skills {
		r, ok := ranks[norm(s)]
		if !ok {
			r = models.SkillRank{Relevance: "medium"}
		}
		r.Skill = s
		a.SkillRanks = append(a.SkillRanks, r)
	}

	edits := []models.BulletEdit{}
	ids := map[string]bool{}
	for _, e := range a.BulletEdits {
		if e.Experience < 0 || e.Experience >= len(d.Experience) {
			continue
		}
		bullets := d.Experience[e.Experience].Bullets
		if e.Bullet < 0 || e.Bullet >= len(bullets) {
			continue
		}
		e.ID = fmt.Sprintf("b%d-%d", e.Experience, e.Bullet)
		e.Original = bullets[e.Bullet]
		e.Suggested = strings.TrimSpace(e.Suggested)
		if ids[e.ID] || e.Suggested == "" || norm(e.Suggested) == norm(e.Original) || len(e.Suggested) > 600 {
			continue
		}
		ids[e.ID] = true
		edits = append(edits, e)
		if len(edits) == 8 {
			break
		}
	}
	a.BulletEdits = edits
	a.SummarySuggested = strings.TrimSpace(a.SummarySuggested)
}

// CleanSelection validates the user's choices against the review and the
// resume. It returns a message for the user when something is wrong.
func CleanSelection(sel models.ReviewSelection, a models.ReviewAnalysis, d models.ResumeDoc) (models.ReviewSelection, string) {
	out := models.ReviewSelection{UseSummary: sel.UseSummary && a.SummarySuggested != ""}
	for _, s := range sel.AddSkills {
		if len(strings.TrimSpace(s)) > 60 {
			return out, "each skill must be under 60 characters"
		}
	}
	out.AddSkills = cleanList(sel.AddSkills, models.MaxSkills)
	onResume := map[string]string{}
	for _, s := range d.Skills {
		onResume[norm(s)] = s
	}
	out.RemoveSkills = []string{}
	for _, s := range cleanList(sel.RemoveSkills, 200) {
		orig, ok := onResume[norm(s)]
		if !ok {
			return out, "“" + s + "” isn't on your resume"
		}
		out.RemoveSkills = append(out.RemoveSkills, orig)
	}
	if n := len(Tailor(d, a, out).Skills); n > models.MaxSkills {
		return out, fmt.Sprintf("a resume should list at most %d skills; remove %d more", models.MaxSkills, n-models.MaxSkills)
	}
	valid := map[string]bool{}
	for _, e := range a.BulletEdits {
		valid[e.ID] = true
	}
	for _, id := range cleanList(sel.BulletIDs, 50) {
		if !valid[id] {
			return out, "unknown bullet edit " + id
		}
		out.BulletIDs = append(out.BulletIDs, id)
	}
	if out.BulletIDs == nil {
		out.BulletIDs = []string{}
	}
	return out, ""
}

// Tailor applies the accepted changes to a copy of the resume. Nothing else
// is changed: skills are only those the user confirmed, bullets only the
// rewrites they accepted.
func Tailor(d models.ResumeDoc, a models.ReviewAnalysis, sel models.ReviewSelection) models.ResumeDoc {
	out := d
	removed := map[string]bool{}
	for _, s := range sel.RemoveSkills {
		removed[norm(s)] = true
	}
	out.Skills = []string{}
	have := map[string]bool{}
	for _, s := range d.Skills {
		if !removed[norm(s)] {
			out.Skills = append(out.Skills, s)
		}
		have[norm(s)] = true
	}
	for _, s := range sel.AddSkills {
		if !have[norm(s)] {
			have[norm(s)] = true
			out.Skills = append(out.Skills, s)
		}
	}
	out.Experience = make([]models.ResumeRole, len(d.Experience))
	for i, r := range d.Experience {
		r.Bullets = append([]string{}, r.Bullets...)
		out.Experience[i] = r
	}
	accepted := map[string]bool{}
	for _, id := range sel.BulletIDs {
		accepted[id] = true
	}
	for _, e := range a.BulletEdits {
		if accepted[e.ID] && e.Experience < len(out.Experience) && e.Bullet < len(out.Experience[e.Experience].Bullets) {
			out.Experience[e.Experience].Bullets[e.Bullet] = e.Suggested
		}
	}
	if sel.UseSummary && a.SummarySuggested != "" {
		out.Summary = a.SummarySuggested
	}
	return out
}
