"""Pin repository-balanced SWE-Gym discovery batches, reserving Verified for independent acceptance."""
import argparse
from collections import Counter, defaultdict
from hashlib import sha256
from itertools import zip_longest
import json
import os
from pathlib import Path
import tempfile
import urllib.request


TRAIN = ('SWE-Gym/SWE-Gym', 'bb94ed9e39bbeb96a7fcbfb533b80f25a7fd59cb', 'train',
         '60569cea74bb281f7a5579467436a2bc1932c6e0c5f2f7fa0d084392abd9ad97')
ACCEPTANCE = ('SWE-bench/SWE-bench_Verified', '78f471bf655a3137b2e8a75af1501690ec009ec3', 'test',
              '030cfd7f2a704c4c0226e7f104c725a3b41230b1d3517f9c915ad7ea5be3fa25')
BATCH_SIZE = 20
PUBLIC = ['instance_id', 'repo', 'base_commit', 'problem_statement']
ORACLE = ['version', 'test_patch', 'FAIL_TO_PASS', 'PASS_TO_PASS']
DEFAULT_CACHE = Path.home()/'.cache/meldra-rsi/swe-gym'
MISSING_IMAGES = frozenset('''
Project-MONAI__MONAI-7604 bokeh__bokeh-13239
conan-io__conan-11803 conan-io__conan-13622 conan-io__conan-13623 conan-io__conan-14185
dask__dask-6683 dask__dask-6871 dask__dask-10723 dask__dask-10800
facebookresearch__hydra-609 facebookresearch__hydra-1540
iterative__dvc-1603 iterative__dvc-4190 iterative__dvc-4872 iterative__dvc-6982 iterative__dvc-9533 iterative__dvc-10386
modin-project__modin-6649 modin-project__modin-7042
pandas-dev__pandas-47585 pandas-dev__pandas-47763 pandas-dev__pandas-47851 pandas-dev__pandas-47900
pandas-dev__pandas-50719 pandas-dev__pandas-50964 pandas-dev__pandas-52074 pandas-dev__pandas-52337
pandas-dev__pandas-52364 pandas-dev__pandas-53257 pandas-dev__pandas-53638 pandas-dev__pandas-53809
pandas-dev__pandas-53938 pandas-dev__pandas-55764 pandas-dev__pandas-57060
pydantic__pydantic-5362 pydantic__pydantic-8262
'''.split())


def snapshot(cache, source):
    repo, rev, split, digest = source
    path = cache/(split+'.parquet')
    if not path.exists():
        cache.mkdir(mode=0o700, parents=True, exist_ok=True)
        url = f'https://huggingface.co/datasets/{repo}/resolve/{rev}/data/{split}-00000-of-00001.parquet'
        with tempfile.NamedTemporaryFile(dir=cache) as f, urllib.request.urlopen(url, timeout=60) as stream:
            while chunk := stream.read(1 << 20):
                f.write(chunk)
            f.flush()
            if sha256(Path(f.name).read_bytes()).hexdigest() != digest:
                raise ValueError('download does not match the pinned '+split+' snapshot')
            try:
                os.link(f.name, path)
            except FileExistsError:
                pass
    if sha256(path.read_bytes()).hexdigest() != digest:
        raise ValueError('cached '+split+' snapshot changed: '+str(path))
    return path


def select_batch(rows, reserved, number):
    groups = defaultdict(list)
    ids = set()
    for row in rows:
        key = row['instance_id'].casefold()
        if key in ids or key in reserved:
            raise ValueError('duplicate instance or discovery/acceptance overlap: '+key)
        ids.add(key)
        if row['instance_id'] not in MISSING_IMAGES:
            groups[row['repo']].append(row)
    ordered = (sorted(groups[repo], key=lambda r: sha256(r['instance_id'].encode()).digest()) for repo in sorted(groups))
    mixed = [r for stripe in zip_longest(*ordered) for r in stripe if r is not None]
    if not 1 <= number <= len(mixed)//BATCH_SIZE:
        raise ValueError('not a full batch in the pinned discovery set')
    return mixed[(number-1)*BATCH_SIZE:number*BATCH_SIZE]


def load_batch(cache, number):
    try:
        import pyarrow.parquet as pq
    except ImportError as exc:
        raise ValueError('install pyarrow in the maintainer Python environment') from exc
    train = snapshot(cache, TRAIN)
    verified = pq.read_table(snapshot(cache, ACCEPTANCE), columns=['instance_id']).column(0).to_pylist()
    reserved = {i.casefold() for i in verified}
    if len(reserved) != len(verified):
        raise ValueError('duplicate acceptance instance')
    rows = pq.read_table(train, columns=PUBLIC[:3]).to_pylist()
    selected = select_batch(rows, reserved, number)
    eligible = sum(r['instance_id'] not in MISSING_IMAGES for r in rows)
    batch = dict(dataset=TRAIN[0], revision=TRAIN[1], split=TRAIN[2], batch=number, batch_size=BATCH_SIZE,
                 pool_size=len(rows), excluded_images=len(rows)-eligible, full_batches=eligible//BATCH_SIZE,
                 remainder=eligible%BATCH_SIZE, tasks=selected,
                 acceptance=dict(dataset=ACCEPTANCE[0], revision=ACCEPTANCE[1],
                 split=ACCEPTANCE[2], reserved=len(reserved)))
    ids = [r['instance_id'] for r in selected]
    tasks = pq.read_table(train, columns=PUBLIC+ORACLE, filters=[('instance_id', 'in', ids)]).to_pylist()
    by_id = {r['instance_id']: r for r in tasks}
    return batch, [by_id[i] for i in ids]


def image_ref(instance):
    return 'xingyaoww/sweb.eval.x86_64.'+instance.lower().replace('__', '_s_')+':latest'


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--batch', type=int, default=1, help='one-based discovery batch number')
    parser.add_argument('--cache', type=Path, default=DEFAULT_CACHE)
    parser.add_argument('--pull', action='store_true', help='also fetch the batch images into the local Docker cache (large)')
    args = parser.parse_args()
    try:
        manifest, tasks = load_batch(args.cache, args.batch)
    except (ValueError, OSError) as exc:
        parser.exit(2, str(exc)+'\n')
    print(json.dumps(dict(manifest, repositories=Counter(r['repo'] for r in tasks)), indent=2), flush=True)
    if args.pull:
        import subprocess
        for task in tasks:
            subprocess.run(['docker', 'pull', '--platform=linux/amd64', image_ref(task['instance_id'])], check=True, timeout=1800)
