package main

import (
 "context"
 "encoding/json"
 "net/http/httptest"
 "strings"
 "testing"
)

// Adapted from a real clipboard capture; unrelated contact and chip data
// are removed. Preserve the display order, duplicate labels and gaps.
const fullSCCSummary = `AIDE À L’ÉLEVAGE aller à l'accueilAIDE À L’ÉLEVAGE
Consulter la fiche d'un chien
Chercher des géniteurs
Race: Boxer
Mon compte
AccueilChienOver The Moon Con Tilia
Over The Moon Con Tilia - Pedigree

Over The Moon Con Tilia
Boxer

Fauve

Coefficient de consanguinité 0.00%
Reconnu
Propriétaire
Caractéristiques
Fau. Mas.Noi.
Né(e) le
25 avril 2018
Numéro LOF
153358/22256
Identifiant
999999999999999
Santé
PS-0 HD-A
ADN
DNA
Titres français
Titres étrangers
Père : Easy Rider V.d. Matenhof
Numéro LOF : Etranger
Mère: Jungle Boogie Con Tilia
Numéro LOF : 146443/25340
CACS(1)
EXCRE
CSAU
PS-0
HD-A
AS-0
DNA
`

const fullSCCChart = `5 générations3 générationsTÉLÉCHARGER LE PDF
Easy Rider V.d. Matenhof
LOF : Etranger
Id : 999999999999999
Fau. Mas.Noi. PBl.Lim.
Afficher les collatérauxEasy Rider V.d. Matenhof
Jungle Boogie Con Tilia
LOF : 146443/25340
Fau. Mas.Noi.
Afficher les collatérauxJungle Boogie Con Tilia
Karnivale de la Finca Sapho
LOF : Etranger
Fau. Mas.Noi.
Afficher les collatérauxKarnivale de la Finca Sapho
Elite V.d. Apenmolen
LOF : Etranger
Afficher les collatérauxElite V.d. Apenmolen
Dizara's Wicked Game
LOF : Etranger
Fau. Mas.Noi. PBl.Lim.
Afficher les collatérauxDizara's Wicked Game
Hula Hoop Con Tilia
LOF : 140797/24695
Fau. Mas.Noi. PBl.Lim.
Afficher les collatérauxHula Hoop Con Tilia
Duque de Loermo
LOF : Etranger
Fau. Bri. Mas.Noi.
Afficher les collatérauxDuque de Loermo
Rus de la Fler Dulce Beso
LOF : Etranger
Fau. Mas.Noi. PBl.Lim.
Afficher les collatérauxRus de la Fler Dulce Beso
Matenhofs Blof V. Numado
LOF : Etranger
Afficher les collatérauxMatenhofs Blof V. Numado
Carmonnova V. Houdringe
LOF : Etranger
Afficher les collatérauxCarmonnova V. Houdringe
Twinkle Star Von Eurozone
LOF : Etranger
Fau. Mas.Noi.
Afficher les collatérauxTwinkle Star Von Eurozone
Chelsey V. Hofmannstal
LOF : Etranger
Fau. Mas.Noi. PBl.Lim.
Afficher les collatérauxChelsey V. Hofmannstal
Hannibal Optima Grata
LOF : Etranger
Fau. Mas.Noi.
Afficher les collatérauxHannibal Optima Grata
Fidji Con Tilia
LOF : 137215/23831
Fau. Mas.Noi. PBl.Lim.
Afficher les collatérauxFidji Con Tilia
Mirlo Del Cabezo la Jara
LOF : Etranger
Mirlo Del Cabezo la Jara
Calma de Loermo
LOF : Etranger
Calma de Loermo
Greco de Rincomar
LOF : Etranger
Fau. Mas.Noi.
Greco de Rincomar
Elmontes Shantal
LOF : Etranger
Fau. Bri. Mas.Noi.
Elmontes Shantal
Franklin-Django V.d. Matenhof
LOF : Etranger
Franklin-Django V.d. Matenhof
Numado Anastasi V.d. Meerpaal
LOF : Etranger
Numado Anastasi V.d. Meerpaal
Mendoza d'Jandilla
LOF : Etranger
Mendoza d'Jandilla
Lochsunart Vanila Ice At Carmondene
LOF : Etranger
Lochsunart Vanila Ice At Carmondene
Arkan de Villa Nika
LOF : Etranger
Arkan de Villa Nika
Koloni Chiara
LOF : Etranger
Koloni Chiara
Ungaro des Hauts du Bentairou
LOF : 122044/18258
Fau. Mas.Noi. PBl.Lim.
Ungaro des Hauts du Bentairou
Donna Z Dybohurky
LOF : Etranger
Donna Z Dybohurky
Ego de Joanxichcan
LOF : Etranger
Ego de Joanxichcan
Anthea Optima Grata
LOF : Etranger
Anthea Optima Grata
Uno Vom Okeler Forst
LOF : Etranger
Fau. Bri. Mas.Noi. PBl.Lim.
Uno Vom Okeler Forst
Utopia Con Tilia
LOF : 121792/20703
Fau. Mas.Noi. PBl.Lim.
Utopia Con Tilia
Axelmose
Axelmose
Jara Del Cabezo de la Jara
Jara Del Cabezo de la Jara
Walker de la Estribera
Walker de la Estribera
Zebra de Loermo
Zebra de Loermo
Jucar Del Cabezo de la Jara
Jucar Del Cabezo de la Jara
Tatu de Los Omeyas
Tatu de Los Omeyas
Crom Del Centurioni
Crom Del Centurioni
Elmonte's Anais-Anais
Elmonte's Anais-Anais
Kevin Mick V. Marvibox Nhsb. 1862461 -Nl-
Kevin Mick V. Marvibox Nhsb. 1862461 -Nl-
Cheryl V.d. Matenhof Nhsb. 1919761 Dys. C
Cheryl V.d. Matenhof Nhsb. 1919761 Dys. C
Aucune information disponible.
Aucune information disponible.
Aucune information disponible.
Aucune information disponible.
Aucune information disponible.
Aucune information disponible.
Tabor de Loermo
Tabor de Loermo
Pilar de la Estribera
Pilar de la Estribera
Wings Santos
Wings Santos
Papucsfalo Alma
Papucsfalo Alma
Catullo Dei Principi Di Piemonte
Catullo Dei Principi Di Piemonte
Rayka des Hauts du Bentairou
Rayka des Hauts du Bentairou
Ravel du Val d'Europe
Ravel du Val d'Europe
Rhea V. Hofmannstam
Rhea V. Hofmannstam
Ago Del Colle Dell'Infinito
Ago Del Colle Dell'Infinito
Ankara de Joanxichcan
Ankara de Joanxichcan
Ravel du Val d'Europe
Ravel du Val d'Europe
Constans Optima Grata
Constans Optima Grata
Orgon Von Fausto
Orgon Von Fausto
Quefilia Vom Okeler Forst
Quefilia Vom Okeler Forst
Sherpa des Jardins de Passiflore
Sherpa des Jardins de Passiflore
Babette Del Cuore Grande
Babette Del Cuore Grande
`
const fullSCCFooter = `CON TILIA
CON TILIA
EN SAVOIR PLUS
AIDE À L’ÉLEVAGE aller à l'accueil
Nous contacter
GENODOG
Mentions Légales
`

const fullSCCActualURL = "https://www.centrale-canine.fr/lofselect/chien/over-moon-con-tilia-6969155"

func fullSCCDog() Dog {
 return Dog{Name:"Over The Moon Con Tilia",Sex:"M",Registrations:[]Ref{{Registry:"LOF",Registration:"153358/22256"}}}
}

func TestManualSCCFullPedigree(t *testing.T) {
 task:=manualQuery{Source:sccSource,Direction:"up"}
 in:=manualInput{URL:fullSCCActualURL,Mode:"profile",Text:fullSCCSummary+fullSCCChart+fullSCCFooter}
 p,e:=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil{t.Fatal(e)}
 if len(p.Profiles)!=1||len(p.Ancestors)!=30||len(p.Warnings)!=1||!strings.Contains(p.Warnings[0],"29 of 32"){t.Fatalf("profile %d ancestors %d",len(p.Profiles),len(p.Ancestors))}
 rec:=p.Profiles[0]
 if rec.URL!=fullSCCActualURL||rec.ID!="over-moon-con-tilia-6969155"||rec.DOB!="2018-04-25"||rec.Colour!="Fauve"||rec.Dam.Registration!="146443/25340"{t.Fatalf("profile %+v",rec)}
 positions:=map[int]Ref{}
 for _,a:=range p.Ancestors{positions[a.Position]=a.Ref}
 if positions[2].Name!="Easy Rider V.d. Matenhof"||positions[4].Name!="Karnivale de la Finca Sapho"||positions[6].Name!="Dizara's Wicked Game"||positions[31].Name!="Utopia Con Tilia"||positions[32].Name!=""{t.Fatalf("positions %+v",positions)}
 if strings.Contains(string(jsonBytes(p)),"999999999999999"){t.Fatal("chip identifier retained")}
 for _,limit:=range []int{0,1,2,3,4,5}{
  result,err:=manualParse(task,fullSCCDog(),nil,in,false,limit)
  want:=(1<<(limit+1))-2;if limit==5{want=30}
  if err!=nil||len(result.Ancestors)!=want{t.Fatalf("limit %d got %d,%v",limit,len(result.Ancestors),err)}
 }
 // A damaged generation is omitted without losing verified direct parents.
 in.Text=strings.Replace(fullSCCSummary+fullSCCChart+fullSCCFooter,"Afficher les collatérauxElite V.d. Apenmolen","",1)
 p,e=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil||len(p.Ancestors)!=2||len(p.Warnings)!=1||!strings.Contains(p.Warnings[0],"slot 5"){t.Fatalf("partial chart: %+v %v",p,e)}
 // Disagreement with a labelled direct parent must not create that link.
 in.Text=strings.Replace(fullSCCSummary+fullSCCChart+fullSCCFooter,"Père : Easy Rider V.d. Matenhof","Père : Wrong Dog",1)
 p,e=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil||len(p.Ancestors)!=0||len(p.Warnings)!=1||p.Profiles[0].Sire!=nil||p.Profiles[0].Dam!=nil{t.Fatalf("disputed parent: %+v %v",p,e)}
 in.Text=fullSCCSummary+fullSCCChart+strings.Repeat("Aucune information disponible.\n",6)+fullSCCFooter
 p,e=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil||len(p.Ancestors)!=56||len(p.Warnings)!=0{t.Fatalf("complete synthetic fifth: %d %v",len(p.Ancestors),e)}
 in.Text=fullSCCSummary+strings.Split(fullSCCChart,"Mirlo Del Cabezo la Jara")[0]+fullSCCFooter
 p,e=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil||len(p.Ancestors)!=14{t.Fatalf("three-generation chart: %d %v",len(p.Ancestors),e)}
}

func TestManualSCCFullDescendants(t *testing.T) {
 task:=manualQuery{Source:sccSource,Direction:"down"}
 summary:=strings.Replace(fullSCCSummary," - Pedigree"," - Descendance",1)
 stats:=`Descendance20 portées, 110 chiots soit une prolificité de 6 chiots
Précédent
1
2
Suivant
Bilan de santé des descendants
HD
Date Partenaire	HD-A	HD-B	HD-C	HD-D	PAS DE RESULTAT	Total
08/02/2022
MASSILIA DU CHENE FEUILLU
0 (0%)	0 (0%)	0 (0%)	0 (0%)	2 (100%)	2 (100%)
Total des descendants	1 (1%)	7 (6%)	10 (9%)	3 (3%)	89 (81%)	110 (100%)
`
 in:=manualInput{URL:fullSCCActualURL,Mode:"offspring",Text:summary+stats+fullSCCFooter}
 if _,err:=manualParse(task,fullSCCDog(),nil,in,true,0);err==nil||!strings.Contains(err.Error(),"mating partners"){t.Fatalf("expected helpful error, got %v",err)}
 in.Text=summary+"Descendance20 portées, 110 chiots soit une prolificité de 6 chiots\nNom\tSexe\tNuméro LOF\nExample Puppy\tFemelle\t170000\n"+stats+fullSCCFooter
 p,e:=manualParse(task,fullSCCDog(),nil,in,true,0)
 if e!=nil||len(p.Children)!=1||len(p.Profiles)!=1||p.Children[0].Sire==nil||p.Children[0].Name!="Example Puppy"{t.Fatalf("%+v %v",p,e)}
}

func TestManualSCCFullPedigreeSave(t *testing.T) {
 db:=testDB(t);ctx:=context.Background()
 if _,e:=db.Exec(`INSERT INTO dogs(id,name,norm,dob,sex) VALUES(1,'Over The Moon Con Tilia','overthemooncontilia','2018-04-25','M');
 INSERT INTO registrations(registry,number,dog_id) VALUES('lof','15335822256',1);
 INSERT INTO roots(dog_id,run,ancestors,ancestor_limit) VALUES(1,1,true,3);
 INSERT INTO jobs(id,root_id,run,dog_id,direction,depth,state) VALUES(1,1,1,1,'up',0,'done');
 SELECT setval('dogs_id_seq',1);SELECT setval('jobs_id_seq',1);`);e!=nil{t.Fatal(e)}
 j:=Job{ID:1,RootID:1,Run:1,DogID:1,Direction:"up"}
 if e:=saveManualFailures(ctx,db,j,map[string]manualFailure{sccSource:{reason:"HTTP 403"}});e!=nil{t.Fatal(e)}
 a:=App{DB:db}
 in:=manualInput{URL:fullSCCActualURL,Mode:"profile",Text:fullSCCSummary+fullSCCChart+fullSCCFooter}
 post:=func()[]byte{
  t.Helper()
  r:=httptest.NewRequest("POST","/api/manual-queries/1/paste",strings.NewReader(string(jsonBytes(in))))
  r.SetPathValue("id","1");w:=httptest.NewRecorder();a.manualSubmit(w,r)
  if w.Code!=200{t.Fatalf("HTTP %d: %s",w.Code,w.Body.String())}
  return w.Body.Bytes()
 }
 var p manualPreview
 if e:=json.Unmarshal(post(),&p);e!=nil||len(p.Ancestors)!=14{t.Fatalf("preview %+v %v",p,e)}
 in.Token=p.Token;post()
 var n int
 if e:=db.QueryRow("SELECT count(*) FROM dogs").Scan(&n);e!=nil||n!=15{t.Fatalf("dogs %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM source_locations WHERE location=$1",in.URL).Scan(&n);e!=nil||n!=15{t.Fatalf("source locations %d %v",n,e)}
 if e:=db.QueryRow("SELECT count(*) FROM dogs c JOIN dogs s ON c.sire_id=s.id WHERE c.name='Easy Rider V.d. Matenhof' AND s.name='Karnivale de la Finca Sapho'").Scan(&n);e!=nil||n!=1{t.Fatalf("sire link %d %v",n,e)}
 // Re-pasting must reuse existing parent positions rather than create duplicates.
 in.Token="";if e:=json.Unmarshal(post(),&p);e!=nil{t.Fatal(e)};in.Token=p.Token;post()
 if e:=db.QueryRow("SELECT count(*) FROM dogs").Scan(&n);e!=nil||n!=15{t.Fatalf("duplicate dogs %d %v",n,e)}
}


func TestManualSCCPedigreeMissingLOFAndUnknownBranches(t *testing.T){
 task:=manualQuery{Source:sccSource,Direction:"up"}
 chart:=strings.Replace(fullSCCChart,`Karnivale de la Finca Sapho
LOF : Etranger
`,`Karnivale de la Finca Sapho
`,1)
 chart=strings.Replace(chart,`Elite V.d. Apenmolen
LOF : Etranger
Afficher les collatérauxElite V.d. Apenmolen`,`Aucune information disponible.
Aucune information disponible.`,1)
 in:=manualInput{URL:fullSCCActualURL,Mode:"profile",Text:fullSCCSummary+chart+fullSCCFooter}
 p,e:=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil{t.Fatal(e)}
 byPos:=map[int]Ref{}
 for _,a:=range p.Ancestors{byPos[a.Position]=a.Ref}
 if byPos[4].Name!="Karnivale de la Finca Sapho"||byPos[4].Registration!=""||byPos[6].Name!="Dizara's Wicked Game"{t.Fatalf("unregistered or shifted ancestors: %+v",byPos)}
 for _,pos:=range []int{5,10,11,20,21,22,23}{if _,ok:=byPos[pos];ok{t.Fatalf("disconnected slot %d imported",pos)}}
 if len(p.Warnings)!=1||!strings.Contains(p.Warnings[0],"behind unknown parents"){t.Fatalf("warnings %+v",p.Warnings)}
 // Remove every LOF field in the chart, including the direct parents.
 var unlabelled []string
 for _,line:=range strings.Split(fullSCCChart,"\n"){if !strings.HasPrefix(line,"LOF :"){unlabelled=append(unlabelled,line)}}
 in.Text=fullSCCSummary+strings.Join(unlabelled,"\n")+fullSCCFooter
 p,e=manualParse(task,fullSCCDog(),nil,in,false,-1)
 if e!=nil||len(p.Ancestors)!=30||p.Profiles[0].Dam.Registration!="146443/25340"{t.Fatalf("unlabelled chart: %+v %v",p,e)}
}
