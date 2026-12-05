// Package ml provides a lightweight, pure-Go Random Forest regressor and
// mistake-penalized reward model for the SpiceRush contract phase.
package ml

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
)

// TrainingSample is one weighted (features -> target reward) observation.
type TrainingSample struct {
	Features []float64 `json:"features"`
	Target   float64   `json:"target"`
	Weight   float64   `json:"weight"`
}

// RFConfig controls Random Forest hyperparameters.
type RFConfig struct {
	NumTrees       int   `json:"numTrees"`
	MaxDepth       int   `json:"maxDepth"`
	MinSamplesLeaf int   `json:"minSamplesLeaf"`
	MaxFeatures    int   `json:"maxFeatures"` // 0 = sqrt(numFeatures)
	Seed           int64 `json:"seed"`
}

// DefaultRFConfig returns a fast, low-latency configuration suitable for
// per-tick inference inside a 500ms-2000ms game tick.
func DefaultRFConfig() RFConfig {
	return RFConfig{
		NumTrees:       25,
		MaxDepth:       6,
		MinSamplesLeaf: 3,
		MaxFeatures:    0, // auto: ceil(sqrt(d))
		Seed:           42,
	}
}

// TreeNode is a single internal split node or leaf in a regression tree.
type TreeNode struct {
	IsLeaf    bool      `json:"isLeaf"`
	Value     float64   `json:"value,omitempty"`
	Feature   int       `json:"feature,omitempty"`
	Threshold float64   `json:"threshold,omitempty"`
	Left      *TreeNode `json:"left,omitempty"`
	Right     *TreeNode `json:"right,omitempty"`
}

// RandomForest is an ensemble of bagged regression trees.
type RandomForest struct {
	Config      RFConfig    `json:"config"`
	NumFeatures int         `json:"numFeatures,omitempty"`
	Trees       []*TreeNode `json:"trees"`
}

// NewRandomForest creates an untrained RandomForest with the given config.
func NewRandomForest(cfg RFConfig) *RandomForest {
	if cfg.NumTrees <= 0 {
		cfg.NumTrees = 25
	}
	if cfg.MaxDepth <= 0 {
		cfg.MaxDepth = 6
	}
	if cfg.MinSamplesLeaf <= 0 {
		cfg.MinSamplesLeaf = 3
	}
	return &RandomForest{Config: cfg}
}

// Fit trains the Random Forest on weighted samples using bootstrap aggregation
// and random feature subsampling at each split.
func (rf *RandomForest) Fit(samples []TrainingSample) error {
	if len(samples) == 0 {
		return fmt.Errorf("cannot fit random forest on empty samples")
	}
	numFeatures := len(samples[0].Features)
	if numFeatures == 0 {
		return fmt.Errorf("samples must have at least 1 feature")
	}

	maxFeat := rf.Config.MaxFeatures
	if maxFeat <= 0 || maxFeat > numFeatures {
		maxFeat = int(math.Ceil(math.Sqrt(float64(numFeatures))))
		if maxFeat < 1 {
			maxFeat = 1
		}
	}

	rng := rand.New(rand.NewSource(rf.Config.Seed))
	rf.NumFeatures = numFeatures
	rf.Trees = make([]*TreeNode, rf.Config.NumTrees)
	n := len(samples)

	for t := 0; t < rf.Config.NumTrees; t++ {
		boot := make([]TrainingSample, n)
		for i := 0; i < n; i++ {
			s := samples[rng.Intn(n)]
			if s.Weight <= 0 {
				s.Weight = 1.0
			}
			boot[i] = s
		}
		rf.Trees[t] = buildTree(boot, 0, rf.Config.MaxDepth, rf.Config.MinSamplesLeaf, maxFeat, numFeatures, rng)
	}
	return nil
}

// Predict returns the mean prediction across all trees in the forest.
func (rf *RandomForest) Predict(features []float64) float64 {
	if len(rf.Trees) == 0 {
		return 0
	}
	var sum float64
	for _, tree := range rf.Trees {
		sum += predictTree(tree, features)
	}
	return sum / float64(len(rf.Trees))
}

// Save writes the trained forest to a JSON file.
func (rf *RandomForest) Save(path string) error {
	raw, err := json.MarshalIndent(rf, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// LoadRandomForest reads a trained forest from a JSON file.
func LoadRandomForest(path string) (*RandomForest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rf RandomForest
	if err := json.Unmarshal(raw, &rf); err != nil {
		return nil, err
	}
	return &rf, nil
}

func predictTree(node *TreeNode, features []float64) float64 {
	for node != nil && !node.IsLeaf {
		if node.Feature >= len(features) || features[node.Feature] <= node.Threshold {
			node = node.Left
		} else {
			node = node.Right
		}
	}
	if node == nil {
		return 0
	}
	return node.Value
}

func buildTree(samples []TrainingSample, depth, maxDepth, minLeaf, maxFeat, numFeatures int, rng *rand.Rand) *TreeNode {
	mean := weightedMean(samples)
	if depth >= maxDepth || len(samples) < 2*minLeaf {
		return &TreeNode{IsLeaf: true, Value: mean}
	}

	parentSSE := weightedSSE(samples, mean)
	if parentSSE <= 1e-9 {
		return &TreeNode{IsLeaf: true, Value: mean}
	}

	// Randomly sample maxFeat distinct feature indices.
	featIdx := rng.Perm(numFeatures)[:maxFeat]

	bestGain := 0.0
	bestFeat := -1
	bestThresh := 0.0
	var bestLeft, bestRight []TrainingSample

	for _, f := range featIdx {
		// Evaluate candidate thresholds from sample values (cap to 16 evenly spaced
		// candidates if there are many samples to keep training fast).
		thresholds := candidateThresholds(samples, f, 16)
		for _, thresh := range thresholds {
			var left, right []TrainingSample
			for _, s := range samples {
				if s.Features[f] <= thresh {
					left = append(left, s)
				} else {
					right = append(right, s)
				}
			}
			if len(left) < minLeaf || len(right) < minLeaf {
				continue
			}
			leftSSE := weightedSSE(left, weightedMean(left))
			rightSSE := weightedSSE(right, weightedMean(right))
			gain := parentSSE - (leftSSE + rightSSE)
			if gain > bestGain {
				bestGain = gain
				bestFeat = f
				bestThresh = thresh
				bestLeft = left
				bestRight = right
			}
		}
	}

	if bestFeat == -1 || bestGain <= 1e-9 {
		return &TreeNode{IsLeaf: true, Value: mean}
	}

	return &TreeNode{
		IsLeaf:    false,
		Feature:   bestFeat,
		Threshold: bestThresh,
		Left:      buildTree(bestLeft, depth+1, maxDepth, minLeaf, maxFeat, numFeatures, rng),
		Right:     buildTree(bestRight, depth+1, maxDepth, minLeaf, maxFeat, numFeatures, rng),
	}
}

func candidateThresholds(samples []TrainingSample, feat, maxCandidates int) []float64 {
	minV, maxV := samples[0].Features[feat], samples[0].Features[feat]
	for _, s := range samples[1:] {
		v := s.Features[feat]
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	if maxV-minV <= 1e-9 {
		return nil
	}
	out := make([]float64, 0, maxCandidates)
	step := (maxV - minV) / float64(maxCandidates+1)
	for i := 1; i <= maxCandidates; i++ {
		out = append(out, minV+step*float64(i))
	}
	return out
}

func weightedMean(samples []TrainingSample) float64 {
	var sumW, sumWY float64
	for _, s := range samples {
		sumW += s.Weight
		sumWY += s.Weight * s.Target
	}
	if sumW == 0 {
		return 0
	}
	return sumWY / sumW
}

func weightedSSE(samples []TrainingSample, mean float64) float64 {
	var sse float64
	for _, s := range samples {
		d := s.Target - mean
		sse += s.Weight * d * d
	}
	return sse
}
