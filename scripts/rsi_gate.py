"""A paired report verdict, never an instruction to apply a change."""
from statistics import median

from rsi_cases import CASES, HOLDOUT


ROUNDS = 3
TARGET_CASES = {'git_review': ('mixed-git',), 'search_files': ('search',),
                'read_file': ('existing',), 'edit_file': ('create', 'replace')}


def paired_metrics(trials, candidate, higher_is_better):
    noise = max(abs(a - repeat) for a, repeat, *_ in trials)
    gains = [(b - a if higher_is_better else a - b) for a, _, b in trials] if candidate else []
    return dict(aa_noise=noise, baseline_median=median(t[0] for t in trials),
                median_gain=median(gains) if gains else None, worst_gain=min(gains) if gains else None)


def judge(rows, live, candidate, target_tool=None):
    expected = {(name, n) for name in CASES for n in range(1, ROUNDS + 1)}
    if len(rows) != len(expected) or {(r['case'], r['round']) for r in rows} != expected:
        return 'insufficient_evidence', 'Missing or duplicate case/round.', {}
    for row in rows:
        if candidate and (row['ab'] in ('candidate_failed', 'candidate_required_rework') or row['b']['outcome'] == 'failed'):
            return 'reject_regression', f"{row['case']} round {row['round']}: candidate failed the oracle or required rework.", {}
    groups = {}
    fixed = []
    scored = TARGET_CASES[target_tool] if target_tool else [name for name in CASES if name != HOLDOUT]
    for name in CASES:
        group = [r for r in rows if r['case'] == name]
        calls, rates = [], []
        outcomes = set()
        for row in group:
            arms = [row[key] for key in (('a', 'repeat', 'b') if candidate else ('a', 'repeat'))]
            if any(arm['outcome'] not in ('first-pass', 'failed') for arm in arms):
                return 'insufficient_evidence', f'{name}: missing an independent verdict.', {}
            comparisons = [row['aa']] + ([row['ab']] if candidate else [])
            if any(c not in ('both_accepted', 'candidate_failed', 'candidate_fixed_failure') for c in comparisons):
                return 'insufficient_evidence', f'{name}: comparison not verified.', {}
            outcomes.update(arm['outcome'] for arm in arms[:2])
            calls.append([arm['dispatches'] for arm in arms])
            percentages = []
            for arm in arms:
                counts = arm['tools'].values()
                if any(t.get(k, 0) for t in counts for k in ('unknown', 'declined', 'cancelled')) or sum(
                        t.get('failed', 0) + t.get('succeeded', 0) for t in counts) != arm['dispatches']:
                    return 'insufficient_evidence', f'{name}: incomplete tool outcomes.', {}
                if target_tool and name in scored:
                    t = arm['tools'].get(target_tool, {})
                    total = t.get('succeeded', 0) + t.get('failed', 0)
                    if not total:
                        return 'insufficient_evidence', f'{name}: no measured calls to {target_tool} in one arm.', {}
                    percentages.append(100 * t.get('succeeded', 0) / total)
            if percentages:
                rates.append(percentages)
        if len(outcomes) != 1 or ((not live or name == HOLDOUT) and outcomes != {'first-pass'}):
            return 'insufficient_evidence', f'{name}: unstable baseline or unverified holdout.', {}
        if name != HOLDOUT and outcomes == {'failed'}:
            fixed.append(name)
        groups[name] = {'tool_dispatches': paired_metrics(calls, candidate, False)}
        if rates:
            groups[name]['tool_success_pct'] = paired_metrics(rates, candidate, True)
    if not live:
        return 'offline_only', 'Scripted provider; this is not evidence of model improvement.', groups
    if not candidate:
        return 'calibration_only', 'A/A only; no candidate was supplied.', groups
    for name, metrics in groups.items():
        if name not in fixed and any(g['worst_gain'] < -g['aa_noise'] for g in metrics.values()):
            return 'insufficient_evidence', f'{name}: a previously correct case regressed beyond its A/A noise.', groups
    if fixed:
        return 'accept', 'Candidate consistently fixed: ' + ', '.join(fixed), groups
    wins = []
    for name in scored:
        g = groups[name]['tool_success_pct' if target_tool else 'tool_dispatches']
        floor = 5 if target_tool else max(1, .05 * g['baseline_median'])
        if g['median_gain'] >= floor and g['median_gain'] > g['aa_noise']:
            wins.append(name)
    if len(wins) > len(scored) // 2:
        return 'accept', 'Gains above the floor and A/A noise in: ' + ', '.join(wins), groups
    return 'insufficient_evidence', 'No repeatable gain above the preselected floor and A/A noise.', groups
