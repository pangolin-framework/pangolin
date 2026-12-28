"""Reproduce the CLI's same-version runtime and local development IdP bundle."""
from pathlib import Path
import argparse
import hashlib
import json

ROOT=Path(__file__).resolve().parents[1]
DEST=ROOT/'internal/scaffold/assets'
OWNERS=('application','domain','kernel','persistence','security','tenancy','events','platform','observability','transport','modules','pangolintest','tools/archguard','internal/savepoint','internal/managedcopy','internal/jsonschema','internal/readsnapshot')

def _in_submodule(p: Path, owner_root: Path) -> bool:
    cur = p.parent
    while cur != owner_root and cur != ROOT:
        if (cur / 'go.mod').is_file():
            return True
        cur = cur.parent
    return False

def source_bytes(path):
    # Git commits and generated .tmpl files use LF. Windows checkouts may
    # still expose CRLF for text=auto inputs such as LICENSE and NOTICE.
    return path.read_bytes().replace(b'\r\n', b'\n')

def bundle():
    result={}
    paths=[ROOT/'go.mod',ROOT/'go.sum',ROOT/'VERSION',ROOT/'LICENSE',ROOT/'NOTICE']
    for owner in OWNERS:
        owner_root = ROOT/owner
        paths.extend(p for p in owner_root.rglob('*') if p.is_file() and not _in_submodule(p, owner_root) and (p.suffix in ('.go','.sql') or p.name=='README.md') and not p.name.endswith('_test.go'))
    for p in paths:result['runtime/'+p.relative_to(ROOT).as_posix()+'.tmpl']=source_bytes(p)
    result['common/internal/devidp/idp.go.tmpl']=source_bytes(ROOT/'internal/testkit/idp/idp.go')
    result['common/deploy/init/001-roles.sql.tmpl']=source_bytes(ROOT/'deploy/compose/postgres-init/001-roles.sql')
    version=(ROOT/'VERSION').read_text(encoding='utf-8-sig').strip()
    gomod_lines=[line for line in (ROOT/'go.mod').read_text().splitlines() if not line.lstrip().startswith('retract ')]
    gomod=('\n'.join(gomod_lines)+'\n').replace('module github.com/pangolin-framework/pangolin','module {{MODULE}}',1)
    gomod+=f'\nrequire github.com/pangolin-framework/pangolin v{version}\n\nreplace github.com/pangolin-framework/pangolin => ./framework\n'
    result['common/go.mod.tmpl']=gomod.encode()
    result['common/go.sum.tmpl']=source_bytes(ROOT/'go.sum')
    manifest={k:hashlib.sha256(v).hexdigest() for k,v in sorted(result.items())}
    result['common/runtime-manifest.json.tmpl']=(json.dumps(manifest,indent=2)+'\n').encode()
    return result

def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('--check',action='store_true');a=p.parse_args()
    expected=bundle()
    if a.check:
        stale=[name for name,raw in expected.items() if not (DEST/name).is_file() or (DEST/name).read_bytes()!=raw]
        extras=[p.relative_to(DEST).as_posix() for p in (DEST/'runtime').rglob('*.tmpl') if p.relative_to(DEST).as_posix() not in expected]
        if stale or extras:raise SystemExit('template source drift: '+', '.join(stale+extras))
        print('same-version runtime bundle verified');return
    for name,raw in expected.items():
        path=DEST/name;path.parent.mkdir(parents=True,exist_ok=True);path.write_bytes(raw)
    print('bundled',len(expected),'same-version sources')
if __name__=='__main__':main()
