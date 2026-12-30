package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGraphDepth(t *testing.T) {
	for _, path := range []string{"?up=-1", "?up=101", "?up=1.5", "?up=", "?up=abc"} {
		if _, err := graphDepth(httptest.NewRequest("GET","/api/dogs/1/pedigree"+path,nil),"up",3); err == nil {
			t.Errorf("accepted invalid depth %s",path)
		}
	}
	r := httptest.NewRequest("GET","/api/dogs/1/pedigree?up=0&down=100",nil)
	if n,err := graphDepth(r,"up",3); err!=nil || n!=0 {t.Fatalf("up=%d, err=%v",n,err)}
	if n,err := graphDepth(r,"down",2); err!=nil || n!=100 {t.Fatalf("down=%d, err=%v",n,err)}
}

func TestPedigreeGraphIntegration(t *testing.T) {
	db:=testDB(t)
	app:=App{DB:db}
	must:=func(err error){t.Helper();if err!=nil{t.Fatal(err)}}
	_,err:=db.Exec(`INSERT INTO dogs(id,name,norm) VALUES
		(1,'Selected','selected'),(2,'Sire','sire'),(3,'Dam','dam'),
		(4,'Shared','shared'),(5,'Granddam','granddam'),(6,'Granddam','granddam'),
		(7,'Son','son'),(8,'Daughter','daughter'),(9,'Shared descendant','shared descendant'),
		(10,'Grandchild','grandchild'),(11,'External mate','external mate');
		UPDATE dogs SET sire_id=2,dam_id=3 WHERE id=1;
		UPDATE dogs SET sire_id=2,dam_id=5 WHERE id=3;
		UPDATE dogs SET sire_id=4,dam_id=6 WHERE id=2;
		UPDATE dogs SET sire_id=4 WHERE id=5;
		UPDATE dogs SET sire_id=1 WHERE id IN (7,8);
		UPDATE dogs SET sire_id=7,dam_id=8 WHERE id=9;
		UPDATE dogs SET sire_id=7,dam_id=11 WHERE id=10`)
	must(err)
	read:=func(path string,status int)pedigreeGraph{
		t.Helper()
		w:=httptest.NewRecorder()
		r:=httptest.NewRequest("GET","/api/dogs/1/pedigree"+path,nil)
		r.SetPathValue("id","1")
		app.pedigree(w,r)
		if w.Code!=status{t.Fatalf("status %d want %d: %s",w.Code,status,w.Body.String())}
		var g pedigreeGraph
		if status==http.StatusOK{must(json.Unmarshal(w.Body.Bytes(),&g))}
		return g
	}
	g:=read("?up=2&down=2",200)
	if g.RootID!=1||g.Up!=2||g.Down!=2||len(g.Nodes)!=10||len(g.Edges)!=12{t.Fatalf("wrong graph: %+v",g)}
	nodes:=map[int64]graphNode{}
	for _,n:=range g.Nodes{if _,ok:=nodes[n.ID];ok{t.Fatalf("duplicate dog %d",n.ID)};nodes[n.ID]=n}
	if _,exists:=nodes[11];exists{t.Fatal("unrelated mate included")}
	if nodes[2].AncestorDepth!=1||nodes[4].AncestorDepth!=2||nodes[9].OffspringDepth!=2{t.Fatalf("incorrect shortest generation distances: %+v",nodes)}
	edges:=map[graphEdge]bool{}
	for _,e:=range g.Edges{if edges[e]{t.Fatalf("duplicate edge %+v",e)};edges[e]=true}
	for _,e:=range []graphEdge{{2,1,"sire"},{2,3,"sire"},{4,2,"sire"},{4,5,"sire"},{7,9,"sire"},{8,9,"dam"}}{
		if !edges[e]{t.Fatalf("missing shared path %+v",e)}
	}
	g=read("?up=1&down=0",200)
	if len(g.Nodes)!=3||len(g.Edges)!=3{t.Fatalf("depth boundary or induced relationship wrong: %+v",g)}
	g=read("?up=0&down=0",200)
	if len(g.Nodes)!=1||len(g.Edges)!=0||g.Edges==nil{t.Fatalf("zero generation graph: %+v",g)}
	g=read("?up=0&down=1",200)
	if len(g.Nodes)!=3||len(g.Edges)!=2{t.Fatalf("offspring only: %+v",g)}
	// Very large family graphs must fail explicitly, never silently truncate.
	_,err=db.Exec(`INSERT INTO dogs(id,name,norm,sire_id)
		SELECT n,'Large family '||n,'largefamily'||n,1 FROM generate_series(10000,11500) n`)
	must(err)
	read("?up=0&down=1",http.StatusUnprocessableEntity)
	read("?up=101",http.StatusBadRequest)
}
