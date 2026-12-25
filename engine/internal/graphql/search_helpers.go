package graphql

import (
	"platrium/internal/search"
)

// maxHitsPage bounds how many hits one request lists.
const maxHitsPage = 100

func toSearchFilter(in *SearchFilter) search.Filter {
	if in == nil {
		return search.Filter{}
	}
	f := search.Filter{
		Place: search.Place(deref(in.Place, SearchPlaceEverywhere)), DriveID: deref(in.DriveID, ""), OwnerID: deref(in.OwnerID, ""),
	}
	for _, t := range in.Types {
		f.Types = append(f.Types, search.Type(t))
	}
	if in.ModifiedFrom != nil {
		f.ModifiedFrom = *in.ModifiedFrom
	}
	if in.ModifiedBefore != nil {
		f.ModifiedBefore = *in.ModifiedBefore
	}
	return f
}

func mapSearchResult(res *search.Result) *SearchHitConnection {
	out := &SearchHitConnection{Edges: []*SearchHitEdge{}, PageInfo: &PageInfo{HasNextPage: res.HasMore}}
	if res.Narrowed != search.NotNarrowed {
		n := SearchNarrowing(res.Narrowed)
		out.Narrowed = &n
	}
	for _, h := range res.Hits {
		hit := &SearchHit{Item: mapDriveItemRecord(h.Item), Location: make([]*Folder, 0, len(h.Location)), Matched: []SearchMatch{}}
		for _, f := range h.Location {
			hit.Location = append(hit.Location, mapFolderRecord(f))
		}
		for _, m := range h.Matched {
			hit.Matched = append(hit.Matched, SearchMatch(m))
		}
		out.Edges = append(out.Edges, &SearchHitEdge{Cursor: h.Cursor, Node: hit})
		out.PageInfo.EndCursor = &h.Cursor
	}
	return out
}
