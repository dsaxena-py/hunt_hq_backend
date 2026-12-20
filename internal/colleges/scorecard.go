package colleges

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// College Scorecard (US Department of Education, collegescorecard.ed.gov),
// a US government work. The institution file gives US universities'
// admission rate, test scores, enrollment and costs; the field-of-study
// file the fields each one awards bachelor's, master's and doctoral
// degrees in. Values are stored as published; "NA" and "PS" (withheld for
// privacy) are left empty.

// Scorecard files, the most recent cohorts. Newer releases get new names:
// pass the current links from collegescorecard.ed.gov/data with
// -scorecard-institutions and -scorecard-fields.
const (
	ScorecardInstitutionsURL = "https://ed-public-download.scorecard.network/downloads/Most-Recent-Cohorts-Institution_11022026.zip"
	ScorecardFieldsURL       = "https://ed-public-download.scorecard.network/downloads/Most-Recent-Cohorts-Field-of-Study_10152026.zip"
)

// scorecardLevels maps CREDLEV to our levels.
var scorecardLevels = map[string]string{"3": "bachelor", "5": "master", "6": "phd"}

// ScorecardSchool is one operating institution's row.
type ScorecardSchool struct {
	UnitID, Name, URL string
	Main              bool
	Official          models.UniversityOfficial
}

// ScorecardField is one field-of-study row we keep.
type ScorecardField struct {
	UnitID string
	models.UniversityField
}

func scoreInt(s string) *int {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || n < 0 {
		return nil // NA, PS, PrivacySuppressed, ""
	}
	v := int(n + 0.5)
	return &v
}

func scoreRate(s string) *float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 || f > 1 {
		return nil
	}
	return &f
}

// ReadScorecardSchools reads the institution file (CSV), keeping operating
// institutions.
func ReadScorecardSchools(r io.Reader) ([]ScorecardSchool, error) {
	var out []ScorecardSchool
	need := []string{"UNITID", "INSTNM", "INSTURL", "MAIN", "CURROPER", "ADM_RATE", "SAT_AVG", "SATVRMID", "SATMTMID",
		"ACTCMMID", "UGDS", "GRADS", "TUITIONFEE_IN", "TUITIONFEE_OUT", "COSTT4_A"}
	err := csvRows(r, need, func(row map[string]string) {
		if row["CURROPER"] != "1" {
			return
		}
		out = append(out, ScorecardSchool{
			UnitID: row["UNITID"], Name: row["INSTNM"], URL: row["INSTURL"], Main: row["MAIN"] == "1",
			Official: models.UniversityOfficial{
				Source: "scorecard", AdmissionRate: scoreRate(row["ADM_RATE"]),
				SATAverage: scoreInt(row["SAT_AVG"]), SATReadingMid: scoreInt(row["SATVRMID"]), SATMathMid: scoreInt(row["SATMTMID"]),
				ACTMid: scoreInt(row["ACTCMMID"]), Undergraduates: scoreInt(row["UGDS"]), Graduates: scoreInt(row["GRADS"]),
				TuitionInState: scoreInt(row["TUITIONFEE_IN"]), TuitionOutOfState: scoreInt(row["TUITIONFEE_OUT"]),
				CostOfAttendance: scoreInt(row["COSTT4_A"]),
			},
		})
	})
	return out, err
}

// ReadScorecardFields reads the field-of-study file (CSV), keeping
// bachelor's, master's and doctoral fields of the given institutions
// that awarded degrees in either reported year.
func ReadScorecardFields(r io.Reader, keep map[string]bool) ([]ScorecardField, error) {
	var out []ScorecardField
	seen := map[string]bool{}
	need := []string{"UNITID", "CIPCODE", "CIPDESC", "CREDLEV", "IPEDSCOUNT1", "IPEDSCOUNT2", "EARN_MDN_1YR", "DEBT_ALL_STGP_EVAL_MDN"}
	err := csvRows(r, need, func(row map[string]string) {
		level, ok := scorecardLevels[row["CREDLEV"]]
		if !ok || !keep[row["UNITID"]] {
			return
		}
		a1, a2 := scoreInt(row["IPEDSCOUNT1"]), scoreInt(row["IPEDSCOUNT2"])
		if (a1 == nil || *a1 == 0) && (a2 == nil || *a2 == 0) {
			return
		}
		k := row["UNITID"] + "/" + row["CIPCODE"] + "/" + level
		if seen[k] {
			return
		}
		seen[k] = true
		title := strings.TrimSuffix(strings.TrimSpace(row["CIPDESC"]), ".")
		out = append(out, ScorecardField{UnitID: row["UNITID"], UniversityField: models.UniversityField{
			CIP: row["CIPCODE"], Level: level, Title: title, Awards: a2,
			EarningsMedian: scoreInt(row["EARN_MDN_1YR"]), DebtMedian: scoreInt(row["DEBT_ALL_STGP_EVAL_MDN"]),
			SearchKey: fold(title),
		}})
	})
	return out, err
}

// ScorecardMatch picks, for each university in the directory, the
// Scorecard institution it is: matched by website or name (Matcher), the
// main campus first, then the one with the same name, then the largest.
func ScorecardMatch(m *Matcher, schools []ScorecardSchool, unis map[uint]models.University) map[uint]ScorecardSchool {
	best := map[uint]ScorecardSchool{}
	score := func(id uint, s ScorecardSchool) int {
		n := 0
		if s.Main {
			n += 4
		}
		if orgKey(s.Name) == orgKey(unis[id].Name) {
			n += 2
		}
		return n
	}
	size := func(s ScorecardSchool) int {
		t := 0
		for _, p := range []*int{s.Official.Undergraduates, s.Official.Graduates} {
			if p != nil {
				t += *p
			}
		}
		return t
	}
	for _, s := range schools {
		id := m.Match(s.URL, s.Name)
		if id == 0 {
			continue
		}
		cur, ok := best[id]
		if !ok || score(id, s) > score(id, cur) || (score(id, s) == score(id, cur) && size(s) > size(cur)) {
			best[id] = s
		}
	}
	return best
}

// ImportScorecard stores Scorecard's figures on the US universities it
// matches and replaces their fields of study.
func ImportScorecard(ctx context.Context, db *gorm.DB, matched map[uint]ScorecardSchool, fields []ScorecardField, now time.Time) (ImportReport, error) {
	var rep ImportReport
	asOf := now.UTC().Format("2006-01-02")
	byUnit := map[string][]models.UniversityField{}
	for _, f := range fields {
		byUnit[f.UnitID] = append(byUnit[f.UnitID], f.UniversityField)
	}
	for uniID, s := range matched {
		list := byUnit[s.UnitID]
		for i := range list {
			list[i].UniversityID = uniID
		}
		o := s.Official
		o.AsOf = asOf
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("university_id = ?", uniID).Delete(&models.UniversityField{}).Error; err != nil {
				return err
			}
			if len(list) > 0 {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(list, 500).Error; err != nil {
					return err
				}
			}
			return tx.Model(&models.University{}).Where("id = ?", uniID).Update("official", datatypes.NewJSONType(o)).Error
		})
		if err != nil {
			return rep, err
		}
		rep.Universities++
		rep.Courses += len(list)
	}
	return rep, nil
}

// OpenCSV returns the CSV inside a zip file (the one ending in .csv, not
// macOS metadata), or the file itself when it isn't a zip.
func OpenCSV(file string) (io.ReadCloser, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return os.Open(file)
	}
	for _, f := range z.File {
		base := path.Base(f.Name)
		if strings.HasSuffix(strings.ToLower(base), ".csv") && !strings.HasPrefix(f.Name, "__MACOSX") && !strings.HasPrefix(base, "._") {
			rc, err := f.Open()
			if err != nil {
				z.Close()
				return nil, err
			}
			return struct {
				io.Reader
				io.Closer
			}{rc, closers{rc, z}}, nil
		}
	}
	z.Close()
	return nil, fmt.Errorf("%s: no CSV inside", file)
}

type closers []io.Closer

func (c closers) Close() error {
	var first error
	for _, x := range c {
		if err := x.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
