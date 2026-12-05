package ml

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
)

// ExperienceRecord is one persisted (features, outcome, reward, weight) line
// in a JSONL training dataset.
type ExperienceRecord struct {
	Features ContractFeatures `json:"features"`
	Outcome  ContractOutcome  `json:"outcome"`
	Reward   float64          `json:"reward"`
	Weight   float64          `json:"weight"`
}

var logFileMu sync.Mutex

// AppendExperience computes the mistake-penalized reward and appends one
// ExperienceRecord as a JSON line to path.
func AppendExperience(path string, f ContractFeatures, o ContractOutcome, p PenaltyConfig) error {
	if path == "" {
		return nil
	}
	reward, weight := ComputeReward(o, p)
	rec := ExperienceRecord{
		Features: f,
		Outcome:  o,
		Reward:   reward,
		Weight:   weight,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}

	logFileMu.Lock()
	defer logFileMu.Unlock()

	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()

	_, err = file.Write(append(line, '\n'))
	return err
}

// LoadExperiences reads a JSONL file written by AppendExperience and returns
// weighted TrainingSamples ready for RandomForest.Fit.
func LoadExperiences(path string) ([]TrainingSample, []ExperienceRecord, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()

	var samples []TrainingSample
	var records []ExperienceRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec ExperienceRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		records = append(records, rec)
		samples = append(samples, TrainingSample{
			Features: rec.Features.Vector(),
			Target:   rec.Reward,
			Weight:   rec.Weight,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	return samples, records, nil
}
