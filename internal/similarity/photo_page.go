package similarity

import (
	"context"
	"golang.org/x/sync/errgroup"
)

// Verify external previews for the winning files. If one was replaced since
// the snapshot, remove its votes and rank the same page again. Other physical
// versions of the logical photos can still win.
func (sel *photoSelection) verifiedPage(ctx context.Context, source string, after photoMatchPosition, count int) ([]PhotoMatchPair, photoMatchPosition, bool, error) {
	checked := make(map[string]bool)
	for {
		hits, pos, more, err := sel.catalog.page(ctx, source, after, count)
		if err != nil {
			return nil, pos, false, err
		}
		var verify []Item
		for _, p := range hits {
			for _, file := range [2]Item{p.Left, p.Right} {
				if sel.preview[file.FileUID] && !checked[file.FileUID] {
					checked[file.FileUID] = true
					verify = append(verify, file)
				}
			}
		}
		valid := make([]bool, len(verify))
		group, gctx := errgroup.WithContext(ctx)
		group.SetLimit(6)
		for i, item := range verify {
			group.Go(func() error {
				if err := gctx.Err(); err != nil {
					return err
				}
				valid[i] = sel.inputs.confirm(item, "", sel.revisions[item.FileUID])
				return nil
			})
		}
		if err = group.Wait(); err != nil {
			return nil, pos, false, err
		}
		retry := false
		for i, item := range verify {
			if valid[i] {
				continue
			}
			file := &sel.catalog.files[sel.catalog.byFile[item.FileUID]]
			for alg := range file.Prints {
				sel.coverage[alg].Indexed--
				sel.coverage[alg].Stale++
			}
			file.Prints = nil
			if item.FileUID == source {
				sel.sourceReady = false
				return nil, pos, false, nil
			}
			retry = true
		}
		if !retry {
			return hits, pos, more, nil
		}
	}
}
