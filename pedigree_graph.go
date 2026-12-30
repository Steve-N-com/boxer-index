package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"

	"github.com/lib/pq"
)

const maxGraphDepth = 100
const maxGraphDogs = 1500

var errGraphTooLarge = errors.New("this pedigree contains more than 1500 dogs; choose fewer generations")

type graphNode struct {
	Dog
	AncestorDepth int `json:"ancestor_depth,omitempty"`
	OffspringDepth int `json:"offspring_depth,omitempty"`
}

type graphEdge struct {
	ParentID int64 `json:"parent_id"`
	ChildID int64 `json:"child_id"`
	Role string `json:"role"`
}

type pedigreeGraph struct {
	RootID int64 `json:"root_id"`
	Up int `json:"up"`
	Down int `json:"down"`
	Nodes []graphNode `json:"nodes"`
	Edges []graphEdge `json:"edges"`
}

func graphDepth(r *http.Request, key string, fallback int) (int, error) {
	if !r.URL.Query().Has(key) {
		return fallback, nil
	}
	n, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil || n < 0 || n > maxGraphDepth {
		return 0, errors.New("generations must be an integer between 0 and 100")
	}
	return n, nil
}

// Traverse in breadth-first order, visiting a dog once per direction. This
// gives the shortest generation distance and does not enumerate every possible
// ancestry path (which can grow exponentially with pedigree collapse).
func graphWalk(ctx context.Context, tx *sql.Tx, root int64, depth int, up bool, dogs map[int64]graphNode) error {
	frontier := []int64{root}
	visited := map[int64]bool{root: true}
	query := "SELECT "+dogCols+" FROM dogs WHERE sire_id=ANY($1) OR dam_id=ANY($1) ORDER BY id LIMIT $2"
	if up {
		query = "SELECT "+dogCols+" FROM dogs WHERE id IN (SELECT sire_id FROM dogs WHERE id=ANY($1) UNION SELECT dam_id FROM dogs WHERE id=ANY($1)) ORDER BY id LIMIT $2"
	}
	for generation := 1; generation <= depth && len(frontier) > 0; generation++ {
		rows, err := tx.QueryContext(ctx, query, pq.Array(frontier), maxGraphDogs+1)
		if err != nil {
			return err
		}
		next := []int64{}
		for rows.Next() {
			d, err := scanDog(rows)
			if err != nil {
				rows.Close()
				return err
			}
			if visited[d.ID] {
				continue
			}
			visited[d.ID] = true
			node, exists := dogs[d.ID]
			if !exists {
				if len(dogs) >= maxGraphDogs {
					rows.Close()
					return errGraphTooLarge
				}
				node.Dog = d
			}
			if up {
				node.AncestorDepth = generation
			} else {
				node.OffspringDepth = generation
			}
			dogs[d.ID] = node
			next = append(next, d.ID)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		frontier = next
	}
	return nil
}

func loadPedigreeGraph(ctx context.Context, db *sql.DB, id int64, up, down int) (pedigreeGraph, error) {
	result := pedigreeGraph{RootID:id, Up:up, Down:down, Nodes:[]graphNode{}, Edges:[]graphEdge{}}
	// Both traversals and every parent link refer to the same snapshot.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation:sql.LevelRepeatableRead, ReadOnly:true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	root, err := scanDog(tx.QueryRowContext(ctx, "SELECT "+dogCols+" FROM dogs WHERE id=$1", id))
	if err != nil {
		return result, err
	}
	dogs := map[int64]graphNode{id:{Dog:root}}
	if err = graphWalk(ctx,tx,id,up,true,dogs); err != nil {
		return result, err
	}
	if err = graphWalk(ctx,tx,id,down,false,dogs); err != nil {
		return result, err
	}
	for _, node := range dogs {
		result.Nodes = append(result.Nodes,node)
	}
	sort.Slice(result.Nodes,func(i,j int)bool{return result.Nodes[i].ID<result.Nodes[j].ID})
	// Include every known link between visible dogs, not just BFS discovery
	// links. A shared ancestor stays a single node with multiple outgoing edges.
	for _, node := range result.Nodes {
		for _, parent := range []struct{ id *int64; role string }{{node.SireID,"sire"},{node.DamID,"dam"}} {
			if parent.id == nil {
				continue
			}
			if _, ok := dogs[*parent.id]; ok {
				result.Edges = append(result.Edges, graphEdge{ParentID:*parent.id,ChildID:node.ID,Role:parent.role})
			}
		}
	}
	return result, tx.Commit()
}

func (a App) pedigree(w http.ResponseWriter,r *http.Request) {
	id, ok := pathID(w,r)
	if !ok {
		return
	}
	up, err := graphDepth(r,"up",3)
	if err != nil {
		problem(w,http.StatusBadRequest,err.Error())
		return
	}
	down, err := graphDepth(r,"down",2)
	if err != nil {
		problem(w,http.StatusBadRequest,err.Error())
		return
	}
	graph, err := loadPedigreeGraph(r.Context(),a.DB,id,up,down)
	if errors.Is(err,errGraphTooLarge) {
		problem(w,http.StatusUnprocessableEntity,err.Error())
		return
	}
	if err != nil {
		a.fail(w,err)
		return
	}
	writeJSON(w,http.StatusOK,graph)
}
