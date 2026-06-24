package game

import (
	"errors"
	"math"
	"math/rand"
)

const (
	WorldWidth   = 1200
	WorldHeight  = 650
	PlayerRadius = 16.0
)

type TerrainKind string

const (
	TerrainRolling   TerrainKind = "rolling"
	TerrainValley    TerrainKind = "valley"
	TerrainPeaks     TerrainKind = "peaks"
	TerrainDunes     TerrainKind = "dunes"
	TerrainTerraces  TerrainKind = "terraces"
	TerrainCanyon    TerrainKind = "canyon"
	TerrainTwinPeaks TerrainKind = "twin_peaks"
	TerrainBasin     TerrainKind = "basin"
)

// Point 使用与 Canvas 一致的坐标系：原点在左上角，Y 轴向下。
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Terrain 使用一维高度图描述地表。Surface[x] 表示该横坐标的地面 Y 值，
// 数值越大代表地面越低。这种表示便于同步和生成圆形弹坑。
type Terrain struct {
	Width   int         `json:"width"`
	Height  int         `json:"height"`
	Kind    TerrainKind `json:"kind"`
	Seed    int64       `json:"seed"`
	Surface []float64   `json:"surface"`
}

// Spawn 是已经贴合地表的玩家出生点。
type Spawn struct {
	X float64
	Y float64
}

// GenerateTerrain 根据种子生成可复现的随机高度图；kind 为空时随机选择地形类型。
func GenerateTerrain(seed int64, kind TerrainKind) Terrain {
	rng := rand.New(rand.NewSource(seed))
	if kind == "" {
		kinds := []TerrainKind{
			TerrainRolling, TerrainValley, TerrainPeaks, TerrainDunes,
			TerrainTerraces, TerrainCanyon, TerrainTwinPeaks, TerrainBasin,
		}
		kind = kinds[rng.Intn(len(kinds))]
	}

	surface := make([]float64, WorldWidth+1)
	phaseA := rng.Float64() * 2 * math.Pi
	phaseB := rng.Float64() * 2 * math.Pi
	for x := range surface {
		t := float64(x) / WorldWidth
		base := 420.0
		switch kind {
		case TerrainValley:
			center := 1 - math.Abs(2*t-1)
			base = 345 + 145*math.Pow(center, 1.7)
			base += 22 * math.Sin(t*5*math.Pi+phaseA)
		case TerrainPeaks:
			base = 425 - 105*math.Abs(math.Sin(t*3*math.Pi+phaseA))
			base += 28 * math.Sin(t*9*math.Pi+phaseB)
		case TerrainDunes:
			base = 420 + 62*math.Sin(t*4*math.Pi+phaseA) + 18*math.Sin(t*13*math.Pi+phaseB)
		case TerrainTerraces:
			wave := 395 + 88*math.Sin(t*2.5*math.Pi+phaseA)
			base = math.Round(wave/34) * 34
		case TerrainCanyon:
			center := (t - 0.5) / 0.16
			base = 335 + 205*math.Exp(-center*center) + 20*math.Sin(t*8*math.Pi+phaseA)
		case TerrainTwinPeaks:
			left := (t - 0.3) / 0.13
			right := (t - 0.7) / 0.13
			base = 490 - 180*math.Exp(-left*left) - 170*math.Exp(-right*right)
			base += 16 * math.Sin(t*10*math.Pi+phaseB)
		case TerrainBasin:
			edge := math.Abs(2*t - 1)
			base = 500 - 150*math.Pow(edge, 1.7) + 18*math.Sin(t*6*math.Pi+phaseA)
		default:
			base = 410 + 75*math.Sin(t*2.5*math.Pi+phaseA) + 35*math.Sin(t*7*math.Pi+phaseB)
		}
		surface[x] = base
	}

	// 低频随机锚点增加同类地图的变化，同时避免生成无法移动的尖锐断层。
	const anchorStep = 80
	anchors := make([]float64, WorldWidth/anchorStep+2)
	for i := range anchors {
		anchors[i] = rng.Float64()*42 - 21
	}
	for x := range surface {
		left := x / anchorStep
		fraction := float64(x%anchorStep) / anchorStep
		smooth := fraction * fraction * (3 - 2*fraction)
		noise := anchors[left]*(1-smooth) + anchors[left+1]*smooth
		surface[x] = clamp(surface[x]+noise, 210, WorldHeight-70)
	}
	addTerrainFeatures(surface, rng, kind)
	passes := 3
	if kind == TerrainTerraces {
		passes = 2
	}
	smoothSurface(surface, passes)

	return Terrain{Width: WorldWidth, Height: WorldHeight, Kind: kind, Seed: seed, Surface: surface}
}

// addTerrainFeatures 在整体轮廓上叠加宽平台、山丘和凹地，使同类地图也有
// 明显不同的战术结构。特征保持足够宽，出生点算法仍能找到安全区域。
func addTerrainFeatures(surface []float64, rng *rand.Rand, kind TerrainKind) {
	featureCount := 2 + rng.Intn(3)
	for feature := 0; feature < featureCount; feature++ {
		center := 110 + rng.Intn(WorldWidth-220)
		halfWidth := 55 + rng.Intn(75)
		amplitude := rng.Float64()*105 - 48
		if kind == TerrainCanyon || kind == TerrainTwinPeaks {
			amplitude *= 0.65
		}

		start := max(0, center-halfWidth)
		end := min(WorldWidth, center+halfWidth)
		if feature%2 == 0 {
			level := clamp(surface[center]+amplitude, 210, WorldHeight-70)
			for x := start; x <= end; x++ {
				distance := math.Abs(float64(x-center)) / float64(halfWidth)
				weight := 1.0
				if distance > 0.62 {
					edge := (distance - 0.62) / 0.38
					weight = 1 - edge*edge*(3-2*edge)
				}
				surface[x] = clamp(surface[x]*(1-weight)+level*weight, 210, WorldHeight-70)
			}
			continue
		}

		for x := start; x <= end; x++ {
			distance := math.Abs(float64(x-center)) / float64(halfWidth)
			weight := (1 + math.Cos(distance*math.Pi)) / 2
			surface[x] = clamp(surface[x]+amplitude*weight, 210, WorldHeight-70)
		}
	}
}

// SurfaceAt 对相邻高度点做线性插值，允许物理对象使用浮点 X 坐标。
func (t Terrain) SurfaceAt(x float64) float64 {
	if len(t.Surface) == 0 {
		return float64(t.Height)
	}
	x = clamp(x, 0, float64(t.Width))
	left := int(math.Floor(x))
	right := min(left+1, t.Width)
	fraction := x - float64(left)
	return t.Surface[left]*(1-fraction) + t.Surface[right]*fraction
}

// HitsGround 判断点是否进入地表以下区域。
func (t Terrain) HitsGround(point Point) bool {
	return point.X >= 0 && point.X <= float64(t.Width) && point.Y >= t.SurfaceAt(point.X)
}

// Crater 用圆的下半轮廓压低高度图，并轻微平滑弹坑边缘。
func (t *Terrain) Crater(center Point, radius float64) {
	if radius <= 0 || len(t.Surface) == 0 {
		return
	}
	start := max(0, int(math.Floor(center.X-radius)))
	end := min(t.Width, int(math.Ceil(center.X+radius)))
	for x := start; x <= end; x++ {
		dx := float64(x) - center.X
		inside := radius*radius - dx*dx
		if inside <= 0 {
			continue
		}
		bottom := center.Y + math.Sqrt(inside)
		if bottom > t.Surface[x] {
			t.Surface[x] = min(bottom, float64(t.Height))
		}
	}
	smoothSurfaceRange(t.Surface, max(1, start-2), min(t.Width-1, end+2), 1)
}

// GenerateSpawns 将地图划分为等宽区域，在每个区域内选择坡度最小的位置，
// 再整平角色脚下的小范围地面，兼顾出生距离和可移动性。
func GenerateSpawns(terrain *Terrain, count int, seed int64) ([]Spawn, error) {
	if count < 2 || count > 8 {
		return nil, errors.New("玩家数量必须在 2～8 之间")
	}
	rng := rand.New(rand.NewSource(seed ^ 0x5deece66d))
	margin := 90
	playable := terrain.Width - margin*2
	segment := float64(playable) / float64(count)
	spawns := make([]Spawn, 0, count)

	for i := 0; i < count; i++ {
		center := float64(margin) + (float64(i)+0.5)*segment
		searchRadius := int(math.Max(24, segment*0.34))
		bestX := int(center)
		bestScore := math.MaxFloat64
		for offset := -searchRadius; offset <= searchRadius; offset += 3 {
			x := int(center) + offset
			if x < margin || x > terrain.Width-margin {
				continue
			}
			slope := math.Abs(terrain.Surface[x+20] - terrain.Surface[x-20])
			localVariation := math.Abs(terrain.Surface[x+8] - terrain.Surface[x-8])
			distancePenalty := math.Abs(float64(offset)) * 0.04
			jitter := rng.Float64() * 0.15
			score := slope + localVariation*1.5 + distancePenalty + jitter
			if score < bestScore {
				bestScore = score
				bestX = x
			}
		}
		flattenSpawnArea(terrain, bestX, 26)
		spawns = append(spawns, Spawn{X: float64(bestX), Y: terrain.SurfaceAt(float64(bestX)) - PlayerRadius})
	}
	return spawns, nil
}

func flattenSpawnArea(terrain *Terrain, center, radius int) {
	level := terrain.Surface[center]
	for x := max(0, center-radius); x <= min(terrain.Width, center+radius); x++ {
		distance := math.Abs(float64(x-center)) / float64(radius)
		blend := 1 - distance*distance*(3-2*distance)
		terrain.Surface[x] = terrain.Surface[x]*(1-blend) + level*blend
	}
}

func smoothSurface(surface []float64, passes int) {
	for range passes {
		smoothSurfaceRange(surface, 1, len(surface)-2, 1)
	}
}

func smoothSurfaceRange(surface []float64, start, end, passes int) {
	if len(surface) < 3 || passes <= 0 || start > end {
		return
	}
	copyOf := make([]float64, len(surface))
	for range passes {
		copy(copyOf, surface)
		for x := start; x <= end; x++ {
			surface[x] = (copyOf[x-1] + copyOf[x]*2 + copyOf[x+1]) / 4
		}
	}
}

func clamp(value, low, high float64) float64 {
	return math.Max(low, math.Min(high, value))
}
