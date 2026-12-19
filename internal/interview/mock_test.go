package interview

import (
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

func TestFromPrep(t *testing.T) {
	p := models.InterviewPack{Questions: []models.PrepQuestion{
		{Category: "technical", Question: "T1"}, {Category: "behavioral", Question: "B1"},
		{Category: "role", Question: "R1"}, {Category: "technical", Question: "T2"},
	}}
	if got := fromPrep(p); got != nil {
		t.Fatalf("4 questions should not be enough: %v", got)
	}
	p.Questions = append(p.Questions, models.PrepQuestion{Category: "motivation", Question: "M1"})
	got := fromPrep(p)
	want := []string{"M1", "B1", "T1", "R1", "T2"} // no second behavioral: the next unused one fills in
	for i, q := range want {
		if got[i].Question != q {
			t.Fatalf("order = %+v", got)
		}
	}
}

func TestFinish(t *testing.T) {
	m := models.MockInterview{Status: models.MockActive, Turns: []models.MockTurn{
		{Status: models.TurnGraded, Feedback: &models.MockFeedback{Score: 4}},
		{Status: models.TurnSkipped},
		{Status: models.TurnGrading},
	}}
	finish(&m)
	if m.Status != models.MockActive {
		t.Fatal("finished with an answer still grading")
	}
	m.Turns[2] = models.MockTurn{Status: models.TurnGraded, Feedback: &models.MockFeedback{Score: 3}}
	finish(&m)
	if m.Status != models.MockDone || m.Score != 3.5 {
		t.Fatalf("finish: %v %v", m.Status, m.Score)
	}
	if current(m.Turns) != -1 || current([]models.MockTurn{{Status: models.TurnSkipped}, {Status: models.TurnFailed}}) != 1 {
		t.Fatal("current")
	}
}
