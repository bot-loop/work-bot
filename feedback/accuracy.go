package feedback

// Rate는 판정이 있는 표본만 분모로 쓰는 비율이다.
type Rate struct {
	Total  int // 대상 실행
	Judged int // 그중 판정이 있는 실행. 분모
	True   int
}

// Value는 비율이다. 판정이 없으면 ok가 false다.
func (r Rate) Value() (value float64, ok bool) {
	if r.Judged == 0 {
		return 0, false
	}
	return float64(r.True) / float64(r.Judged), true
}

func (r *Rate) add(run Run, latest map[Key]Score, name string, want func(Run, string) bool) {
	r.Total++
	s, ok := latest[Key{run.ID, name}]
	if !ok {
		return
	}
	r.Judged++
	if want(run, s.Value) {
		r.True++
	}
}

// Count는 runs 가운데 name 판정이 있는 실행과 그 값이 want를 만족하는 실행을 센다.
func Count(runs []Run, latest map[Key]Score, name string, want func(Run, string) bool) Rate {
	var r Rate
	for _, run := range runs {
		r.add(run, latest, name, want)
	}
	return r
}

// SameRoute는 사람이 고른 분기가 봇이 고른 분기와 같은지 본다.
func SameRoute(run Run, label string) bool {
	return string(run.Route) == label
}

// Band는 확신 구간 [From, To) 하나의 분기 정확도다. 마지막 구간은 To를 포함한다.
type Band struct {
	From, To float64
	Rate     Rate
}

var bandEdges = []float64{0, 0.5, 0.6, 0.7, 0.8, 0.9, 1}

// Bands는 분류 모델이 분기를 고른 실행의 구간별 정확도다.
func Bands(runs []Run, latest map[Key]Score) []Band {
	bands := make([]Band, len(bandEdges)-1)
	for i := range bands {
		bands[i] = Band{From: bandEdges[i], To: bandEdges[i+1]}
	}
	for _, run := range runs {
		if run.Confidence == nil {
			continue
		}
		i := len(bands) - 1
		for i > 0 && *run.Confidence < bands[i].From {
			i--
		}
		bands[i].Rate.add(run, latest, RouteLabel, SameRoute)
	}
	return bands
}
