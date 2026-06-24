package game

import (
	"math"
	"slices"
	"testing"
)

func TestTerrainIsDeterministicAndBounded(t *testing.T) {
	first := GenerateTerrain(42, TerrainRolling)
	second := GenerateTerrain(42, TerrainRolling)
	if !slices.Equal(first.Surface, second.Surface) {
		t.Fatal("same seed must generate the same terrain")
	}
	if len(first.Surface) != WorldWidth+1 {
		t.Fatalf("surface length = %d, want %d", len(first.Surface), WorldWidth+1)
	}
	for x, y := range first.Surface {
		if y < 200 || y > WorldHeight-60 {
			t.Fatalf("surface[%d] = %.2f is out of bounds", x, y)
		}
	}
}

func TestSpawnsAreSeparatedAndOnGround(t *testing.T) {
	terrain := GenerateTerrain(100, TerrainPeaks)
	spawns, err := GenerateSpawns(&terrain, 4, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i, spawn := range spawns {
		if math.Abs((spawn.Y+PlayerRadius)-terrain.SurfaceAt(spawn.X)) > 0.01 {
			t.Fatalf("spawn %d is not standing on terrain", i)
		}
		if i > 0 && spawn.X-spawns[i-1].X < 120 {
			t.Fatalf("spawn distance %.2f is too small", spawn.X-spawns[i-1].X)
		}
	}
}

func TestCraterRemovesTerrain(t *testing.T) {
	terrain := GenerateTerrain(7, TerrainDunes)
	x := 600.0
	before := terrain.SurfaceAt(x)
	terrain.Crater(Point{X: x, Y: before}, 50)
	after := terrain.SurfaceAt(x)
	if after <= before+45 {
		t.Fatalf("crater center moved from %.2f to %.2f, expected substantial removal", before, after)
	}
}

func TestAllTerrainKindsSupportSpawns(t *testing.T) {
	kinds := []TerrainKind{
		TerrainRolling, TerrainValley, TerrainPeaks, TerrainDunes,
		TerrainTerraces, TerrainCanyon, TerrainTwinPeaks, TerrainBasin,
	}
	for index, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			terrain := GenerateTerrain(int64(900+index), kind)
			spawns, err := GenerateSpawns(&terrain, 8, int64(900+index))
			if err != nil {
				t.Fatal(err)
			}
			if len(spawns) != 8 {
				t.Fatalf("spawn count = %d, want 8", len(spawns))
			}
			for _, spawn := range spawns {
				if spawn.X < 60 || spawn.X > WorldWidth-60 {
					t.Fatalf("spawn x %.2f is too close to map edge", spawn.X)
				}
			}
		})
	}
}
