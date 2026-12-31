package project

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestTurnsAreFair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns, order := NewTurns(1), []string{}
		first, err := turns.Take(t.Context(), "greedy", nil)
		if err != nil {
			t.Fatal(err)
		}
		// One person comes with many projects, and another one later with a single one.
		for _, person := range []string{"greedy", "greedy", "greedy", "modest"} {
			go func() {
				done, err := turns.Take(t.Context(), person, nil)
				if err != nil {
					t.Error(err)
					return
				}
				order = append(order, person)
				time.Sleep(time.Minute)
				done()
			}()
			synctest.Wait()
		}
		first()
		time.Sleep(time.Hour)
		synctest.Wait()
		if want := []string{"modest", "greedy", "greedy", "greedy"}; !slices.Equal(order, want) {
			t.Errorf("order %q, want %q", order, want)
		}
	})
}

func TestNobodyTakesAllPlaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turns := NewTurns(2)
		one, _ := turns.Take(t.Context(), "greedy", nil)
		gone, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if _, err := turns.Take(gone, "greedy", nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a second place for the same person: %v", err)
		}
		other, err := turns.Take(t.Context(), "modest", func() { t.Error("waits although there is a place") })
		if err != nil {
			t.Fatal(err)
		}
		one()
		other()
		if turns.free != 2 || len(turns.waiting) != 0 || len(turns.busy) != 0 {
			t.Errorf("left: %+v", turns)
		}
	})
}
