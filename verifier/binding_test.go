package verifier

// Version 2 of BOUND in both verifiers (CONTRACT.md §2.3, §9.1): what a grant's
// line says of the scorer, and every fault of the two new members.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// grantRows are one run on each line. The fault is done before the run is hashed, so
// that what the report says is said of the fault alone. The Python twin's tests read
// the same lines out of this file. A row gives what is not as in the first one:
//
//	versions         of BOUND, a run for each; 0 is a run without one
//	bound            the text of BOUND for the versions 0, 1 and 2, with ' for " and <ab> for "ab" 32 times
//	digest, says     what stands there for DIGEST and SAYS
//	change           a text in it, and what takes its place
//	scored, recheck  the details of these records, whose intent_seq begins at 1; an empty one is left out
//	label            their scorer_id
//	but              another scorer_id by intent_seq; null leaves it out
//	end              the type of the last record
//	odd              a text in the lines once they are hashed, and in hex what the file has for it
//	want             what the report says
const grantRows = `
{"name":"each answer is yes","versions":[2],"bound":["","{'binding_version':1,'intent_spec_hash':'<11>','rule_artifact_hash':'<33>','approving_keyid':'Zo\\u00eb','unit':'desk-one','unit_version':2,'unit_record':'<22>','owner_keyid':'owner \\u00eb','action_digest':'DIGEST'}","{'binding_version':2,'intent_spec_hash':'<11>','rule_artifact_hash':'<33>','approving_keyid':'Zo\\u00eb','unit':'desk-one','unit_version':2,'unit_record':'<22>','owner_keyid':'owner \\u00eb','action_digest':'DIGEST','trust_root':'<e5>','scorer_says_given':SAYS}"],"digest":"<ab>","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","change":["",""],"scored":["alpha:PASS","beta:PASS","gamma:PASS"],"recheck":["beta:PASS","gamma:PASS"],"label":"live","but":{},"odd":["",""],"end":"ACHIEVED","want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"yes once","says":"[['alpha','yes','']]","scored":["alpha:PASS"],"recheck":[],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"yes twice","says":"[['alpha','yes','yes']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"no beside yes","says":"[['alpha','no',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"unsaid beside yes","says":"[['alpha','yes',''],['beta','unsaid','unsaid'],['gamma','yes','yes']]","want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"no and unsaid beside yes","says":"[['alpha','unsaid',''],['beta','yes','yes'],['gamma','no','no']]","want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"yes first alone","says":"[['alpha','yes',''],['beta','no','no'],['gamma','no','no']]","want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"yes last alone","says":"[['alpha','no',''],['beta','no','no'],['gamma','no','yes']]","want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"no last alone","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','no']]","want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"yes, then no at dispatch","says":"[['alpha','yes','no']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"no, then yes at dispatch","says":"[['alpha','no','yes']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"yes, then unsaid at dispatch","says":"[['alpha','yes','unsaid']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"unsaid, then yes at dispatch","says":"[['alpha','unsaid','yes']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"want":"VERIFIED grant:bound-action scorer-says:part-given"}
{"name":"each answer is no","says":"[['alpha','no',''],['beta','no','no'],['gamma','no','no']]","want":"VERIFIED grant:bound-action scorer-says:not-given"}
{"name":"no once","says":"[['alpha','no','']]","scored":["alpha:PASS"],"recheck":[],"want":"VERIFIED grant:bound-action scorer-says:not-given"}
{"name":"no beside unsaid","says":"[['alpha','unsaid',''],['beta','unsaid','unsaid'],['gamma','no','unsaid']]","want":"VERIFIED grant:bound-action scorer-says:not-given"}
{"name":"unsaid, then no at dispatch","says":"[['alpha','unsaid','no']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"want":"VERIFIED grant:bound-action scorer-says:not-given"}
{"name":"each answer is unsaid","says":"[['alpha','unsaid',''],['beta','unsaid','unsaid'],['gamma','unsaid','unsaid']]","want":"VERIFIED grant:bound-action scorer-says:nothing"}
{"name":"unsaid once","says":"[['alpha','unsaid','']]","scored":["alpha:PASS"],"recheck":[],"want":"VERIFIED grant:bound-action scorer-says:nothing"}
{"name":"forced","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","want":"VERIFIED grant:bound-action scorer-says:forced"}
{"name":"forced once","says":"[['alpha','forced','']]","scored":["alpha:PASS"],"recheck":[],"label":"forced","want":"VERIFIED grant:bound-action scorer-says:forced"}
{"name":"no digest, each answer is yes","digest":"","want":"VERIFIED grant:bound scorer-says:given"}
{"name":"no digest, no beside yes","digest":"","says":"[['alpha','no',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"VERIFIED grant:bound scorer-says:part-given"}
{"name":"no digest, each answer is no","digest":"","says":"[['alpha','no',''],['beta','no','no'],['gamma','no','no']]","want":"VERIFIED grant:bound scorer-says:not-given"}
{"name":"no digest, each answer is unsaid","digest":"","says":"[['alpha','unsaid',''],['beta','unsaid','unsaid'],['gamma','unsaid','unsaid']]","want":"VERIFIED grant:bound scorer-says:nothing"}
{"name":"no digest, forced","digest":"","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","want":"VERIFIED grant:bound scorer-says:forced"}
{"name":"no unit","change":["'unit':'desk-one','unit_version':2,'unit_record':'<22>','owner_keyid':'owner \\u00eb'","'unit':'','unit_version':0,'unit_record':'','owner_keyid':''"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"an empty key id","change":["'Zo\\u00eb'","''"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"the greatest unit version","change":["'unit_version':2","'unit_version':2147483647"],"want":"VERIFIED grant:bound-action scorer-says:given"}

{"name":"a name with a comma and a space","says":"[['a, b','yes','yes']]","scored":["a, b:PASS"],"recheck":["a, b:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name with a line end","says":"[['a\\u000ab\\u000d','yes','yes']]","scored":["a\nb\r:PASS"],"recheck":["a\nb\r:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name with a character that is not printed","says":"[['\\u007f\\u0000','yes','yes']]","scored":["\u007f\u0000:PASS"],"recheck":["\u007f\u0000:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name outside the first plane","says":"[['\\ud83d\\udd11 \\u00eb','yes','yes']]","scored":["\ud83d\udd11 \u00eb:PASS"],"recheck":["\ud83d\udd11 \u00eb:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name with a line separator","says":"[['a\\u2028b\\u0085','yes','yes']]","scored":["a\u2028b\u0085:PASS"],"recheck":["a\u2028b\u0085:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name with a wide colon","says":"[['a\\uff1ab','yes','yes']]","scored":["a\uff1ab:PASS"],"recheck":["a\uff1ab:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name that looks like the end of an entry","says":"[['a\\',\\'forced\\',\\'\\'],[\\'b\\\\','yes','yes']]","scored":["a\",\"forced\",\"\"],[\"b\\:PASS"],"recheck":["a\",\"forced\",\"\"],[\"b\\:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"the words as names","says":"[['forced','yes',''],['no','yes','yes'],['PASS','yes','yes'],[' ','yes','']]","scored":["forced:PASS","no:PASS","PASS:PASS"," :PASS"],"recheck":["no:PASS","PASS:PASS"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"two names that differ in letter case","says":"[['alpha','yes',''],['Alpha','yes','']]","scored":["alpha:PASS","Alpha:PASS"],"recheck":[],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"two names that differ in a space","says":"[['alpha','yes',''],['alpha ','yes','']]","scored":["alpha:PASS","alpha :PASS"],"recheck":[],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a name through an escape in the file","odd":["alpha:PASS","5c75303036316c7068613a50415353"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a pair of surrogates in the file","says":"[['\\ud83d\\udd11','yes','yes']]","scored":["\ud83d\udd11:PASS"],"recheck":["\ud83d\udd11:PASS"],"odd":["\ud83d\udd11","5c75643833645c7564643131"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"a byte in a name that is no UTF-8","says":"[['a\\ufffd','yes','yes']]","scored":["a\ufffd:PASS"],"recheck":["a\ufffd:PASS"],"odd":["\ufffd","ff"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"two bytes of a character of three","says":"[['a\\ufffd\\ufffd','yes','yes']]","scored":["a\ufffd\ufffd:PASS"],"recheck":["a\ufffd\ufffd:PASS"],"odd":["\ufffd\ufffd","e282"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"half of a surrogate pair as three bytes","says":"[['a\\ufffd\\ufffd\\ufffd','yes','yes']]","scored":["a\ufffd\ufffd\ufffd:PASS"],"recheck":["a\ufffd\ufffd\ufffd:PASS"],"odd":["\ufffd\ufffd\ufffd","eda080"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"the first half of a surrogate pair in a name","says":"[['a\\ufffd','yes','yes']]","scored":["a\ufffd:PASS"],"recheck":["a\ufffd:PASS"],"odd":["\ufffd","5c7564383364"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"the second half of a surrogate pair in a name","says":"[['a\\ufffd','yes','yes']]","scored":["a\ufffd:PASS"],"recheck":["a\ufffd:PASS"],"odd":["\ufffd","5c7564643131"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"the halves of a surrogate pair the wrong way round","says":"[['a\\ufffd\\ufffd','yes','yes']]","scored":["a\ufffd\ufffd:PASS"],"recheck":["a\ufffd\ufffd:PASS"],"odd":["\ufffd\ufffd","5c75646431315c7564383364"],"want":"VERIFIED grant:bound-action scorer-says:given"}
{"name":"two bytes that are no UTF-8 where BOUND has one character","says":"[['a\\ufffd','yes','yes']]","scored":["a\ufffd\ufffd:PASS"],"recheck":["a\ufffd\ufffd:PASS"],"odd":["\ufffd\ufffd","c0ff"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"two names that read alike","says":"[['\\ufffd','yes',''],['\\ufffd','yes','']]","scored":["\ufffd:PASS","\ufffd:PASS"],"recheck":[],"odd":["\ufffd","ff"],"want":"REFUTED bound-form"}

{"name":"an old grant","versions":[1],"want":"VERIFIED grant:bound-action"}
{"name":"an old grant with no digest","versions":[1],"digest":"","want":"VERIFIED grant:bound"}
{"name":"an old grant with no unit","versions":[1],"change":["'unit':'desk-one','unit_version':2,'unit_record':'<22>','owner_keyid':'owner \\u00eb'","'unit':'','unit_version':0,'unit_record':'','owner_keyid':''"],"want":"VERIFIED grant:bound-action"}
{"name":"an old grant, forced","versions":[1],"label":"forced","want":"VERIFIED grant:bound-action"}
{"name":"an old grant, one label changed","versions":[1],"but":{"1":"forced"},"want":"VERIFIED grant:bound-action"}
{"name":"an old grant, a third label","versions":[1],"but":{"3":"other"},"want":"VERIFIED grant:bound-action"}
{"name":"an old grant, a label left out","versions":[1],"but":{"5":null},"want":"VERIFIED grant:bound-action"}
{"name":"an old grant, no digest and a label changed","versions":[1],"digest":"","but":{"2":"forced"},"want":"VERIFIED grant:bound"}
{"name":"an old grant, criteria that BOUND does not name","versions":[1],"scored":["alpha:PASS","alpha"],"recheck":["other:PASS"],"want":"VERIFIED grant:bound-action"}
{"name":"a grant without BOUND, one label changed","versions":[0],"but":{"1":"forced"},"want":"VERIFIED grant:unbound"}
{"name":"a grant without BOUND, a label left out","versions":[0],"but":{"5":null},"want":"VERIFIED grant:unbound"}
{"name":"a shadow run","versions":[0],"end":"SHADOW_RECORDED","want":"VERIFIED"}
{"name":"a shadow run, one label changed","versions":[0],"end":"SHADOW_RECORDED","but":{"1":"forced"},"want":"VERIFIED"}
{"name":"a shadow run, a third label","versions":[0],"end":"SHADOW_RECORDED","but":{"3":"other"},"want":"VERIFIED"}
{"name":"a shadow run, a label left out","versions":[0],"end":"SHADOW_RECORDED","but":{"5":null},"want":"VERIFIED"}
{"name":"a refusal, one label changed","versions":[0],"end":"FAILED","scored":["alpha:PASS","beta:FAIL"],"recheck":[],"but":{"2":"forced"},"want":"VERIFIED"}
{"name":"a refusal, a third label","versions":[0],"end":"FAILED","scored":["alpha:PASS","beta:FAIL"],"recheck":[],"but":{"1":"other"},"want":"VERIFIED"}
{"name":"a refusal at dispatch, a label left out","versions":[0],"end":"FAILED_AT_DISPATCH","recheck":["beta:PASS","gamma:FAIL"],"but":{"5":null},"want":"VERIFIED"}

{"name":"version 3","change":["'binding_version':2","'binding_version':3"],"want":"UNVERIFIABLE bound-version"}
{"name":"version 3 in the form of version 1","versions":[1],"change":["'binding_version':1","'binding_version':3"],"want":"UNVERIFIABLE bound-version"}
{"name":"version 3 in a form not known here","bound":["","","{'binding_version':3,"],"want":"UNVERIFIABLE bound-version"}
{"name":"version 3, a label and a name changed","change":["'binding_version':2","'binding_version':3"],"scored":["other:PASS","beta:PASS","gamma:PASS"],"but":{"1":"forced"},"want":"UNVERIFIABLE bound-version"}
{"name":"version 10","change":["'binding_version':2","'binding_version':10"],"want":"UNVERIFIABLE bound-version"}
{"name":"version 12","change":["'binding_version':2","'binding_version':12"],"want":"UNVERIFIABLE bound-version"}
{"name":"version 20","change":["'binding_version':2","'binding_version':20"],"want":"UNVERIFIABLE bound-version"}
{"name":"a version of 2 more than 2 to the 64","change":["'binding_version':2","'binding_version':18446744073709551618"],"want":"UNVERIFIABLE bound-version"}
{"name":"version 0","change":["'binding_version':2","'binding_version':0"],"want":"REFUTED bound-form"}
{"name":"version 2 with a leading zero","change":["'binding_version':2","'binding_version':02"],"want":"REFUTED bound-form"}
{"name":"version 3 with a leading zero","change":["'binding_version':2","'binding_version':03"],"want":"REFUTED bound-form"}
{"name":"version 2.0","change":["'binding_version':2","'binding_version':2.0"],"want":"REFUTED bound-form"}
{"name":"version 3.0","change":["'binding_version':2","'binding_version':3.0"],"want":"REFUTED bound-form"}
{"name":"version 3e0","change":["'binding_version':2","'binding_version':3e0"],"want":"REFUTED bound-form"}
{"name":"version -3","change":["'binding_version':2","'binding_version':-3"],"want":"REFUTED bound-form"}
{"name":"version 3 as a text","change":["'binding_version':2","'binding_version':'3'"],"want":"REFUTED bound-form"}
{"name":"version 3 in digits of another script","change":["'binding_version':2","'binding_version':\u0663"],"want":"REFUTED bound-form"}
{"name":"version 3 behind a space","change":["'binding_version':2","'binding_version': 3"],"want":"REFUTED bound-form"}
{"name":"version 3 and nothing more","bound":["","","{'binding_version':3}"],"want":"REFUTED bound-form"}
{"name":"version 3 behind a line end","change":["{'binding_version':2","\n{'binding_version':3"],"want":"REFUTED bound-form"}
{"name":"the version left out","change":["'binding_version':2,",""],"want":"REFUTED bound-form"}

{"name":"version 2 in the form of version 1","versions":[1],"change":["'binding_version':1","'binding_version':2"],"want":"REFUTED bound-form"}
{"name":"version 1 in the form of version 2","change":["'binding_version':2","'binding_version':1"],"want":"REFUTED bound-form"}
{"name":"version 1 with a trust root","versions":[1],"change":["}",",'trust_root':'<e5>'}"],"want":"REFUTED bound-form"}
{"name":"version 1 with the scorer's words","versions":[1],"change":["}",",'scorer_says_given':SAYS}"],"want":"REFUTED bound-form"}
{"name":"the trust root left out","change":[",'trust_root':'<e5>'",""],"want":"REFUTED bound-form"}
{"name":"the scorer's words left out","change":[",'scorer_says_given':SAYS",""],"want":"REFUTED bound-form"}
{"name":"the new members change places","change":["'trust_root':'<e5>','scorer_says_given':SAYS","'scorer_says_given':SAYS,'trust_root':'<e5>'"],"want":"REFUTED bound-form"}
{"name":"the trust root before the digest","change":["'action_digest':'DIGEST','trust_root':'<e5>'","'trust_root':'<e5>','action_digest':'DIGEST'"],"want":"REFUTED bound-form"}
{"name":"the trust root twice","change":[",'trust_root':'<e5>'",",'trust_root':'<e5>','trust_root':'<e5>'"],"want":"REFUTED bound-form"}
{"name":"the scorer's words twice","change":["}",",'scorer_says_given':SAYS}"],"want":"REFUTED bound-form"}
{"name":"a member between the new ones","change":[",'scorer_says_given'",",'more':'','scorer_says_given'"],"want":"REFUTED bound-form"}
{"name":"trust_root in other letters","change":["'trust_root'","'Trust_Root'"],"want":"REFUTED bound-form"}
{"name":"scorer_says_given in other letters","change":["'scorer_says_given'","'Scorer_Says_Given'"],"want":"REFUTED bound-form"}
{"name":"a space before the new members","change":[",'trust_root'",", 'trust_root'"],"want":"REFUTED bound-form"}
{"name":"an empty trust root","change":["'<e5>'","''"],"want":"REFUTED bound-form"}
{"name":"a short trust root","change":["'<e5>'","'e5e5'"],"want":"REFUTED bound-form"}
{"name":"a trust root of 63 digits","change":["'<e5>'","'5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5'"],"want":"REFUTED bound-form"}
{"name":"a trust root of 65 digits","change":["'<e5>'","'5<e5>'"],"want":"REFUTED bound-form"}
{"name":"a trust root in upper case","change":["'<e5>'","'<E5>'"],"want":"REFUTED bound-form"}
{"name":"a trust root with a letter that is no digit","change":["'<e5>'","'<g5>'"],"want":"REFUTED bound-form"}
{"name":"a trust root with a prefix","change":["'<e5>'","'sha256:<e5>'"],"want":"REFUTED bound-form"}
{"name":"a trust root with a line end","change":["'<e5>'","'<e5>\\u000a'"],"want":"REFUTED bound-form"}
{"name":"null for the trust root","change":["'<e5>'","null"],"want":"REFUTED bound-form"}
{"name":"a number for the trust root","change":["'<e5>'","7"],"want":"REFUTED bound-form"}

{"name":"no entry","says":"[]","scored":[],"recheck":[],"want":"REFUTED bound-form"}
{"name":"no entry beside three records","says":"[]","want":"REFUTED bound-form"}
{"name":"null for the entries","says":"null","scored":[],"recheck":[],"want":"REFUTED bound-form"}
{"name":"an object for the entries","says":"{'alpha':'yes'}","scored":["alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a text for the entries","says":"'alpha'","scored":["alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"the texts of one entry without its brackets","says":"['alpha','yes','']","scored":["alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"an entry with no text","says":"[['alpha','yes',''],[]]","scored":["alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"an entry with one text","says":"[['alpha','yes',''],['beta']]","scored":["alpha:PASS","beta:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"an entry with two texts","says":"[['alpha','yes'],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"an entry with four texts","says":"[['alpha','yes','',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"the last entry with four texts","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes','yes']]","want":"REFUTED bound-form"}
{"name":"null for an entry","says":"[['alpha','yes',''],null]","scored":["alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"null for a name","says":"[[null,'yes',''],['beta','yes','yes'],['gamma','yes','yes']]","scored":[":PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-form"}
{"name":"null for a first word","says":"[['alpha',null,''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"null for a second word","says":"[['alpha','yes',null],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a number for a name","says":"[[7,'yes',''],['beta','yes','yes'],['gamma','yes','yes']]","scored":["7:PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-form"}
{"name":"true for a word","says":"[['alpha',true,''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"an object for an entry","says":"[{'alpha':'yes'}]","scored":["alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a list for a word","says":"[['alpha','yes',['']],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a space in an entry","says":"[['alpha','yes', ''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a space between entries","says":"[['alpha','yes',''], ['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a space before the last bracket","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes'] ]","want":"REFUTED bound-form"}
{"name":"a comma behind the last entry","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes'],]","want":"REFUTED bound-form"}
{"name":"a comma behind the last text","says":"[['alpha','yes','',],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"no comma between entries","says":"[['alpha','yes','']['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"an empty name","says":"[['','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","scored":[":PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-form"}
{"name":"an empty name last","says":"[['alpha','yes',''],['','yes','yes']]","scored":["alpha:PASS",":PASS"],"recheck":[":PASS"],"want":"REFUTED bound-form"}
{"name":"a name with a colon","says":"[['a:b','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","scored":["a:b:PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-form"}
{"name":"a name that ends in a colon, last","says":"[['alpha','yes',''],['beta:','yes','yes']]","scored":["alpha:PASS","beta::PASS"],"recheck":["beta::PASS"],"want":"REFUTED bound-form"}
{"name":"a name twice","says":"[['alpha','yes',''],['alpha','yes','']]","scored":["alpha:PASS","alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a name twice, with another between","says":"[['alpha','yes',''],['beta','yes','yes'],['alpha','no','']]","scored":["alpha:PASS","beta:PASS","alpha:PASS"],"recheck":["beta:PASS"],"want":"REFUTED bound-form"}
{"name":"a printable character of a name escaped","says":"[['\\u0061lpha','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a colon of a name escaped","says":"[['a\\u003ab','yes','']]","scored":["a:b:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a digit of an escape in a name in upper case","says":"[['\\u00EB','yes','']]","scored":["\u00eb:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a character of a name not escaped","says":"[['\u00eb','yes','']]","scored":["\u00eb:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a byte in BOUND that is no UTF-8","says":"[['\ufffd','yes','']]","scored":["\ufffd:PASS"],"recheck":[],"odd":["\ufffd","ff"],"want":"REFUTED bound-form"}
{"name":"a line end in a name not escaped","says":"[['a\nb','yes','']]","scored":["a\nb:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a short escape in a name","says":"[['a\\nb','yes','']]","scored":["a\nb:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a slash in a name escaped","says":"[['a\\/b','yes','']]","scored":["a/b:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a name in BOUND with the first half of a surrogate pair","says":"[['\\ud83d','yes','']]","scored":["\ufffd:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"a name in BOUND with the second half of a surrogate pair","says":"[['\\udd11','yes','']]","scored":["\ufffd:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"an escape in a name that breaks off","says":"[['a\\ud8','yes','']]","scored":["a\ufffd:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"an empty first word","says":"[['alpha','',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"an empty first word at a criterion asked twice","says":"[['alpha','yes',''],['beta','','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a first word that is none","says":"[['alpha','maybe',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a second word that is none","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','maybe']]","want":"REFUTED bound-form"}
{"name":"yes in other letters","says":"[['alpha','Yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"forced in other letters","says":"[['alpha','Forced','']]","scored":["alpha:PASS"],"recheck":[],"label":"forced","want":"REFUTED bound-form"}
{"name":"a word that goes on","says":"[['alpha','yes',''],['beta','not','no'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a word with a space","says":"[['alpha','yes',''],['beta','yes','yes '],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a space for a second word","says":"[['alpha','yes',' '],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a word escaped","says":"[['alpha','\\u0079es',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a label for a word","says":"[['alpha','live',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"forced beside yes","says":"[['alpha','forced',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"yes beside forced","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','yes','forced']]","label":"forced","want":"REFUTED bound-form"}
{"name":"forced last beside no","says":"[['alpha','no',''],['beta','no','no'],['gamma','no','forced']]","want":"REFUTED bound-form"}
{"name":"forced beside unsaid","says":"[['alpha','unsaid',''],['beta','forced','forced'],['gamma','unsaid','unsaid']]","want":"REFUTED bound-form"}
{"name":"forced, then yes at dispatch","says":"[['alpha','forced','yes']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"label":"forced","want":"REFUTED bound-form"}
{"name":"forced, then unsaid at dispatch","says":"[['alpha','forced','unsaid']]","scored":["alpha:PASS"],"recheck":["alpha:PASS"],"label":"forced","want":"REFUTED bound-form"}

{"name":"no text","bound":["","",""],"want":"REFUTED bound-form"}
{"name":"a space","versions":[1,2],"change":[",'unit'",", 'unit'"],"want":"REFUTED bound-form"}
{"name":"a space before it","versions":[1,2],"change":["{"," {"],"want":"REFUTED bound-form"}
{"name":"a line end after it","versions":[1,2],"change":["}","}\n"],"want":"REFUTED bound-form"}
{"name":"two members change places","versions":[1,2],"change":["'unit':'desk-one','unit_version':2","'unit_version':2,'unit':'desk-one'"],"want":"REFUTED bound-form"}
{"name":"a member left out","versions":[1,2],"change":[",'owner_keyid':'owner \\u00eb'",""],"want":"REFUTED bound-form"}
{"name":"a member more","versions":[1,2],"change":["}",",'more':''}"],"want":"REFUTED bound-form"}
{"name":"a member twice","versions":[1,2],"change":[",'unit_version':2",",'unit_version':1,'unit_version':2"],"want":"REFUTED bound-form"}
{"name":"a member in other letters","versions":[1,2],"change":["'unit_record'","'Unit_Record'"],"want":"REFUTED bound-form"}
{"name":"null for a text","versions":[1,2],"change":["'owner \\u00eb'","null"],"want":"REFUTED bound-form"}
{"name":"a printable character escaped","versions":[1,2],"change":["'owner ","'\\u006fwner "],"want":"REFUTED bound-form"}
{"name":"a digit of an escape in upper case","versions":[1,2],"change":["Zo\\u00eb","Zo\\u00EB"],"want":"REFUTED bound-form"}
{"name":"the first half of a surrogate pair","versions":[1,2],"change":["Zo\\u00eb","Zo\\ud83d"],"want":"REFUTED bound-form"}
{"name":"the second half of a surrogate pair","versions":[1,2],"change":["Zo\\u00eb","Zo\\udd11"],"want":"REFUTED bound-form"}
{"name":"an escape that breaks off","versions":[1,2],"change":["Zo\\u00eb","Zo\\ud8"],"want":"REFUTED bound-form"}
{"name":"a character not escaped","versions":[1,2],"change":["Zo\\u00eb","Zo\u00eb"],"want":"REFUTED bound-form"}
{"name":"a digest in upper case","versions":[1,2],"change":["DIGEST","<AB>"],"want":"REFUTED bound-form"}
{"name":"a short digest","versions":[1,2],"change":["DIGEST","abab"],"want":"REFUTED bound-form"}
{"name":"a unit version with a leading zero","versions":[1,2],"change":["'unit_version':2","'unit_version':02"],"want":"REFUTED bound-form"}
{"name":"a unit version above the limit","versions":[1,2],"change":["'unit_version':2","'unit_version':2147483648"],"want":"REFUTED bound-form"}
{"name":"a unit with no owner","versions":[1,2],"change":["'owner \\u00eb'","''"],"want":"REFUTED bound-form"}
{"name":"a unit with no record","versions":[1,2],"change":["<22>",""],"want":"REFUTED bound-form"}
{"name":"a short record address","versions":[1,2],"change":["<22>","2222"],"want":"REFUTED bound-form"}
{"name":"a record with no unit","versions":[1,2],"change":["'unit':'desk-one','unit_version':2","'unit':'','unit_version':0"],"want":"REFUTED bound-form"}
{"name":"a unit and version 0","versions":[1,2],"change":["'unit_version':2","'unit_version':0"],"want":"REFUTED bound-form"}
{"name":"a unit that begins with a hyphen","versions":[1,2],"change":["desk-one","-desk"],"want":"REFUTED bound-form"}
{"name":"a unit of 64 characters","versions":[1,2],"change":["desk-one","<dd>"],"want":"REFUTED bound-form"}
{"name":"a unit in capitals","versions":[1,2],"change":["desk-one","DESK"],"want":"REFUTED bound-form"}

{"name":"BOUND in a shadow run","end":"SHADOW_RECORDED","want":"REFUTED bound-misplaced"}
{"name":"a key that is not the reserved one","digest":"","odd":["idempotency_key\"","6964656d706f74656e63795f6b6579223a226f74686572222c226d6f726522"],"want":"REFUTED key-not-reserved"}
{"name":"another specification","versions":[1,2],"change":["<11>","<44>"],"want":"REFUTED bound-spec-mismatch"}
{"name":"another rule artifact","versions":[1,2],"change":["<33>","<44>"],"want":"REFUTED bound-rule-mismatch"}
{"name":"another digest","versions":[1,2],"change":["DIGEST","<cd>"],"want":"REFUTED bound-digest-mismatch"}

{"name":"the first name changed","says":"[['other','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a middle name changed","says":"[['alpha','yes',''],['other','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"the last name changed","says":"[['alpha','yes',''],['beta','yes','yes'],['other','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a name changed in letter case","says":"[['Alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a name with a space more","says":"[['alpha ','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"the first name left out","says":"[['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"the last name left out","says":"[['alpha','yes',''],['beta','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a last name left out that was asked once","says":"[['alpha','yes','yes']]","scored":["alpha:PASS","beta:PASS"],"recheck":["alpha:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a name added in front","says":"[['other','yes',''],['alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a name added in the middle","says":"[['alpha','yes',''],['other','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a name added at the end","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','yes'],['other','yes','']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a name moved, the second words as they were","says":"[['beta','yes','yes'],['alpha','yes',''],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a name moved with its second word","says":"[['alpha','yes',''],['gamma','yes','yes'],['beta','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"the names of two that were asked once moved","says":"[['beta','yes',''],['alpha','yes','']]","scored":["alpha:PASS","beta:PASS"],"recheck":[],"want":"REFUTED bound-criteria-mismatch"}
{"name":"the RECHECK records moved","recheck":["gamma:PASS","beta:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a second word where none belongs","says":"[['alpha','yes','yes'],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a second word and no RECHECK record","recheck":[],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a second word missing","says":"[['alpha','yes',''],['beta','yes',''],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"the last second word missing","says":"[['alpha','yes',''],['beta','yes','yes'],['gamma','yes','']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"every second word missing","says":"[['alpha','yes',''],['beta','yes',''],['gamma','yes','']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a second word moved to another criterion","says":"[['alpha','yes','yes'],['beta','yes',''],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"a SCORED record more","scored":["alpha:PASS","beta:PASS","gamma:PASS","other:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a SCORED record twice","scored":["alpha:PASS","alpha:PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"no SCORED record","scored":[],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a RECHECK record twice","recheck":["beta:PASS","gamma:PASS","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a RECHECK record of another criterion","recheck":["beta:PASS","alpha:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a criterion that did not pass","scored":["alpha:PASS","beta:FAIL","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a criterion that did not pass at dispatch","recheck":["beta:PASS","gamma:UNEVALUABLE"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a criterion without its score","scored":["alpha","beta:PASS","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a SCORED record without a detail","scored":["","beta:PASS","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a criterion with its score twice","scored":["alpha:PASS:PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"a score in small letters","scored":["alpha:pass","beta:PASS","gamma:PASS"],"want":"REFUTED bound-criteria-mismatch"}
{"name":"two criteria in one record","says":"[['alpha','yes',''],['beta','yes','']]","scored":["alpha:PASS\nbeta:PASS"],"recheck":[],"want":"REFUTED bound-criteria-mismatch"}
{"name":"no digest and a name changed","digest":"","says":"[['other','yes',''],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"no digest and a second word missing","digest":"","says":"[['alpha','yes',''],['beta','yes',''],['gamma','yes','yes']]","want":"REFUTED bound-criteria-mismatch"}
{"name":"forced and a name changed","says":"[['alpha','forced',''],['other','forced','forced'],['gamma','forced','forced']]","label":"forced","want":"REFUTED bound-criteria-mismatch"}
{"name":"unsaid and a name changed","says":"[['alpha','unsaid',''],['other','unsaid','unsaid'],['gamma','unsaid','unsaid']]","want":"REFUTED bound-criteria-mismatch"}

{"name":"the first label from live to forced","but":{"1":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"a middle label from live to forced","but":{"3":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"the first RECHECK label from live to forced","but":{"4":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"the last label from live to forced","but":{"5":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"each label from live to forced","label":"forced","want":"REFUTED bound-scorer-id"}
{"name":"the first label a third text","but":{"1":"other"},"want":"REFUTED bound-scorer-id"}
{"name":"a middle label a third text","but":{"3":"other"},"want":"REFUTED bound-scorer-id"}
{"name":"the last label a third text","but":{"5":"other"},"want":"REFUTED bound-scorer-id"}
{"name":"a label in other letters","but":{"2":"Live"},"want":"REFUTED bound-scorer-id"}
{"name":"a label with a space","but":{"2":"live "},"want":"REFUTED bound-scorer-id"}
{"name":"an empty label","but":{"2":""},"want":"REFUTED bound-scorer-id"}
{"name":"a word for a label","but":{"2":"yes"},"want":"REFUTED bound-scorer-id"}
{"name":"the first label left out","but":{"1":null},"want":"REFUTED bound-scorer-id"}
{"name":"a middle label left out","but":{"3":null},"want":"REFUTED bound-scorer-id"}
{"name":"the last label left out","but":{"5":null},"want":"REFUTED bound-scorer-id"}
{"name":"each label left out","but":{"1":null,"2":null,"3":null,"4":null,"5":null},"want":"REFUTED bound-scorer-id"}
{"name":"forced, the first label live","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"1":"live"},"want":"REFUTED bound-scorer-id"}
{"name":"forced, a middle label live","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"3":"live"},"want":"REFUTED bound-scorer-id"}
{"name":"forced, the last label live","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"5":"live"},"want":"REFUTED bound-scorer-id"}
{"name":"forced, each label live","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","want":"REFUTED bound-scorer-id"}
{"name":"forced, the first label a third text","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"1":"other"},"want":"REFUTED bound-scorer-id"}
{"name":"forced, a middle label a third text","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"3":"other"},"want":"REFUTED bound-scorer-id"}
{"name":"forced, the last label a third text","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"5":"other"},"want":"REFUTED bound-scorer-id"}
{"name":"forced, the first label left out","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"1":null},"want":"REFUTED bound-scorer-id"}
{"name":"forced, a middle label left out","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"3":null},"want":"REFUTED bound-scorer-id"}
{"name":"forced, the last label left out","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"5":null},"want":"REFUTED bound-scorer-id"}
{"name":"each answer is no, a label forced","says":"[['alpha','no',''],['beta','no','no'],['gamma','no','no']]","but":{"5":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"each answer is unsaid, a label forced","says":"[['alpha','unsaid',''],['beta','unsaid','unsaid'],['gamma','unsaid','unsaid']]","but":{"5":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"no digest and a label changed","digest":"","but":{"5":"forced"},"want":"REFUTED bound-scorer-id"}
{"name":"no digest, forced and a label left out","digest":"","says":"[['alpha','forced',''],['beta','forced','forced'],['gamma','forced','forced']]","label":"forced","but":{"5":null},"want":"REFUTED bound-scorer-id"}

{"name":"a form fault before another specification","change":["<11>","<44>"],"says":"[['alpha','yes'],['beta','yes','yes'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"a name twice before another digest","change":["DIGEST","<cd>"],"says":"[['alpha','yes',''],['alpha','yes','']]","scored":["alpha:PASS","alpha:PASS"],"recheck":[],"want":"REFUTED bound-form"}
{"name":"forced beside yes before another rule artifact","change":["<33>","<44>"],"says":"[['alpha','yes',''],['beta','forced','forced'],['gamma','yes','yes']]","want":"REFUTED bound-form"}
{"name":"another specification before a name changed","change":["<11>","<44>"],"scored":["other:PASS","beta:PASS","gamma:PASS"],"want":"REFUTED bound-spec-mismatch"}
{"name":"another rule artifact before a label changed","change":["<33>","<44>"],"but":{"1":"forced"},"want":"REFUTED bound-rule-mismatch"}
{"name":"another digest before a name and a label changed","change":["DIGEST","<cd>"],"scored":["other:PASS","beta:PASS","gamma:PASS"],"but":{"1":"forced"},"want":"REFUTED bound-digest-mismatch"}
{"name":"a name changed before a label changed","scored":["alpha:PASS","beta:PASS","other:PASS"],"but":{"1":"forced"},"want":"REFUTED bound-criteria-mismatch"}
{"name":"a word changed and no new hash","odd":["gamma\\\",\\\"yes","67616d6d615c222c5c226e6f"],"want":"REFUTED hash-mismatch"}
{"name":"a second word changed and no new hash","odd":["\\\"yes\\\"]]","5c226e6f5c225d5d"],"want":"REFUTED hash-mismatch"}
{"name":"a name in BOUND changed and no new hash","odd":["\\\"alpha\\\"","5c226f746865725c22"],"want":"REFUTED hash-mismatch"}
{"name":"the trust root changed and no new hash","odd":["trust_root\\\":\\\"e5","74727573745f726f6f745c223a5c226536"],"want":"REFUTED hash-mismatch"}
{"name":"a RECHECK record left out before a label changed","recheck":["beta:PASS"],"but":{"1":"forced"},"want":"REFUTED bound-criteria-mismatch"}
`

type grantRow struct {
	Name            string
	Versions        []int
	Bound           [3]string
	Digest, Says    string
	Change          [2]string
	Scored, Recheck []string
	Label           string
	But             map[string]*string
	Odd             [2]string
	End, Want       string
}

// grantRun is one intent: its lines, without their "seq", and what the report
// says of it.
type grantRun struct {
	id, want string
	lines    []string
}

var rowLines = strings.FieldsFunc(grantRows, func(c rune) bool { return c == '\n' })

func readRow(t *testing.T, line string) grantRow {
	t.Helper()
	if !strings.HasPrefix(line, `{"name":`) {
		t.Fatalf("the twin's tests would pass over %s", line)
	}
	var row grantRow
	for _, text := range []string{rowLines[0], line} {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&row); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	return row
}

func grantRuns(t *testing.T) []grantRun {
	t.Helper()
	var runs []grantRun
	for _, line := range rowLines {
		row := readRow(t, line)
		for _, version := range row.Versions {
			runs = append(runs, row.run(t, version))
		}
	}
	return runs
}

var digitsRe = regexp.MustCompile(`<(..)>`)

// inFull is a text of a row as it stands in a record.
func inFull(s string) string {
	return digitsRe.ReplaceAllStringFunc(strings.ReplaceAll(s, "'", `"`), func(m string) string {
		return strings.Repeat(m[1:3], 32)
	})
}

func (row grantRow) run(t *testing.T, version int) grantRun {
	t.Helper()
	id := fmt.Sprintf("%s v%d", row.Name, version)
	var recs []map[string]any
	add := func(typ, detail string) map[string]any {
		recs = append(recs, map[string]any{"type": typ, "detail": detail, "intent_id": id, "intent_seq": len(recs)})
		return recs[len(recs)-1]
	}
	score := func(typ string, details []string) {
		for _, detail := range details {
			label, changed := row.But[strconv.Itoa(len(recs))]
			rec := add(typ, detail)
			if detail == "" {
				delete(rec, "detail")
			}
			if !changed {
				rec["scorer_id"] = row.Label
			} else if label != nil {
				rec["scorer_id"] = *label
			}
		}
	}
	add("DECLARED", id)
	score("SCORED", row.Scored)
	score("RECHECK", row.Recheck)
	key := id + ":" + inFull(row.Digest)
	if row.End == "ACHIEVED" {
		add("IDEMPOTENCY_RESERVED", key)
	}
	if version > 0 {
		text := row.Bound[version]
		if !strings.Contains(text, row.Change[0]) {
			t.Fatalf("%s: no %s in %s", id, row.Change[0], text)
		}
		text = strings.Replace(text, row.Change[0], row.Change[1], 1)
		add("BOUND", inFull(strings.NewReplacer("DIGEST", row.Digest, "SAYS", row.Says).Replace(text)))
	}
	last := add(row.End, id)
	if traceTypes[row.End] {
		last["idempotency_key"], last["intent_spec_hash"], last["rule_artifact_hash"] = key, inFull("<11>"), inFull("<33>")
	}

	var hashed []record
	for n, rec := range recs {
		detail, _ := rec["detail"].(string)
		hashed = append(hashed, record{IntentSeq: int64(n), Type: rec["type"].(string), Detail: detail})
	}
	last["trajectory_hash"] = trajectoryHash(hashed)
	odd, err := hex.DecodeString(row.Odd[1])
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	run := grantRun{id: id, want: row.Want}
	for _, rec := range recs {
		line, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if row.Odd[0] != "" {
			line = bytes.ReplaceAll(line, []byte(row.Odd[0]), odd)
		}
		run.lines = append(run.lines, string(line))
	}
	return run
}

// checkRuns puts the runs into one feed, a record of each in turn, and compares
// the report line for line.
func checkRuns(t *testing.T, overall Verdict, runs ...grantRun) {
	t.Helper()
	var feed []byte
	seq := 0
	for n, more := 0, true; more; n++ {
		more = false
		for _, run := range runs {
			if n < len(run.lines) {
				seq++
				feed = fmt.Appendf(feed, "{\"seq\":%d,%s\n", seq, run.lines[n][1:])
				more = true
			}
		}
	}
	report := Render(Verify(feed))
	got := strings.Split(report, "\n")
	if len(got) != len(runs)+2 { // the last line, and nothing behind it
		t.Fatalf("a line for each of %d runs and one more, got\n%s", len(runs), report)
	}
	for n, run := range runs {
		if want := "intent " + strings.ReplaceAll(run.id, " ", `\u0020`) + " " + run.want; got[n] != want {
			t.Errorf("got  %s\nwant %s", got[n], want)
		}
	}
	if !strings.HasPrefix(got[len(runs)], "RESULT: "+string(overall)+" ") {
		t.Errorf("got  %s\nwant %s", got[len(runs)], overall)
	}
}

func TestEachGrantByItself(t *testing.T) {
	for _, run := range grantRuns(t) {
		t.Run(run.id, func(t *testing.T) {
			verdict, _, _ := strings.Cut(run.want, " ")
			checkRuns(t, Verdict(verdict), run)
		})
	}
}

func TestEveryGrantInOneFeed(t *testing.T) {
	checkRuns(t, Refuted, grantRuns(t)...)
}

// A feed can hold grants from before and after an update: each is read by its
// own version, and one of a later version leaves the others their lines.
func TestBothVersionsInOneFeed(t *testing.T) {
	runs := grantRuns(t)
	named := func(ids ...string) (out []grantRun) {
		for _, id := range ids {
			n := slices.IndexFunc(runs, func(run grantRun) bool { return run.id == id })
			if n < 0 {
				t.Fatalf("no run %q", id)
			}
			out = append(out, runs[n])
		}
		return out
	}
	known := named("an old grant v1", "each answer is yes v2", "no beside yes v2", "each answer is no v2", "each answer is unsaid v2",
		"forced v2", "a shadow run v0", "an old grant, forced v1", "an old grant, a label left out v1")
	checkRuns(t, Verified, known...)
	checkRuns(t, Unverifiable, append(known, named("version 3 v2", "an old grant with no digest v1")...)...)
	checkRuns(t, Refuted, append(known, named("the last label from live to forced v2", "an old grant, one label changed v1")...)...)
}

// Nothing sets a limit to a policy's criteria.
func TestFiveHundredCriteria(t *testing.T) {
	for last, want := range map[string]string{
		"yes":   "VERIFIED grant:bound-action scorer-says:given",
		"no":    "VERIFIED grant:bound-action scorer-says:part-given",
		"maybe": "REFUTED bound-form",
	} {
		row := readRow(t, rowLines[0])
		var says, details []string
		for n := range 500 {
			says = append(says, fmt.Sprintf("['criterion %d','yes','yes']", n))
			details = append(details, fmt.Sprintf("criterion %d:PASS", n))
		}
		says[499] = "['criterion 499','yes','" + last + "']"
		row.Says, row.Scored, row.Recheck, row.Want = "["+strings.Join(says, ",")+"]", details, details, want
		verdict, _, _ := strings.Cut(want, " ")
		checkRuns(t, Verdict(verdict), row.run(t, 2))
	}
}
