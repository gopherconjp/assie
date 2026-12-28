package routine

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/config"
)

func (rt *Routines) Items() (version string, items []string, err error) {
	b, err := rt.File.Current()
	if err != nil {
		return "", nil, err
	}
	items, err = config.RoutineItems(b)
	if err != nil {
		return "", nil, fmt.Errorf("routines.yaml を項目に分けられません。オーナーに手で直してもらってください: %w", err)
	}
	return sharedfile.Version(b), items, nil
}

func (rt *Routines) Add(args query.AddRoutineArgs) ([]byte, error) {
	return rt.File.Edit(args.Version, func(b []byte) ([]byte, error) {
		next, err := config.AddRoutine(b, args.Routine)
		if err != nil {
			return nil, err
		}
		return next, rt.check(next, 0)
	})
}

func (rt *Routines) Change(args query.ChangeRoutineArgs) ([]byte, error) {
	return rt.File.Edit(args.Version, func(b []byte) ([]byte, error) {
		next, err := config.ChangeRoutine(b, args.Number, args.Current, args.Routine)
		if err != nil {
			return nil, err
		}
		if string(next) == string(b) {
			return nil, errors.New("変わるところがありません")
		}
		return next, rt.check(next, args.Number)
	})
}

func (rt *Routines) Remove(args query.RemoveRoutineArgs) error {
	_, err := rt.File.Edit(args.Version, func(b []byte) ([]byte, error) {
		return config.RemoveRoutine(b, args.Number, args.Current)
	})
	return err
}

func (rt *Routines) check(file []byte, number int) error {
	rs, err := config.ParseRoutines(file)
	if err != nil {
		return err
	}
	i := cmp.Or(number, len(rs)) - 1
	var others []registered
	for _, r := range slices.Concat(rt.Fixed, rs[:i], rs[i+1:]) {
		if added, invalid := register(others, r); invalid == nil {
			others = append(others, added)
		}
	}
	_, err = register(others, rs[i])
	return err
}
