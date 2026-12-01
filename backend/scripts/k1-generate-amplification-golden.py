#!/usr/bin/env python3
"""Compile unchanged kiro.rs high-cache amplification primitives for golden comparisons.

Extracted verbatim from src/anthropic/cache.rs (CacheAmplification, to_target_ratio_usage)
and src/anthropic/prompt_cache.rs (effective_cache_read_ratio, deterministic_ratio_unit).
"""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile

p = argparse.ArgumentParser(description=__doc__)
p.add_argument('--source', type=Path, required=True)
p.add_argument('--output', type=Path, required=True)
p.add_argument('--commit', default='5b5bfaf4')
a = p.parse_args()

def show(path):
    return subprocess.check_output(['git', 'show', a.commit + ':' + path], cwd=a.source, text=True)

cache = show('src/anthropic/cache.rs')
prompt = show('src/anthropic/prompt_cache.rs')

def block(src, start):
    pos = src.index(start)
    end = src.index('{', pos)
    depth, i = 1, end + 1
    while depth:
        depth += (src[i] == '{') - (src[i] == '}')
        i += 1
    return src[pos:i]

amplification = block(cache, 'impl CacheAmplification {')
target = block(cache, '    fn to_target_ratio_usage(')
ratio = block(prompt, 'fn effective_cache_read_ratio(')
unit = block(prompt, 'fn deterministic_ratio_unit(')
spread = 'const TARGET_READ_RATIO_SPREAD: f64 = 0.03;'
assert spread in prompt

code = '''#![allow(dead_code)]
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct CacheAmplification { pub token_scale: f64, pub max_simulated_input_tokens: i32, pub cap_jitter_min_tokens: i32, pub cap_jitter_max_tokens: i32, pub scale_min_input_tokens: i32, pub jitter_seed: u64 }
#[derive(Debug, Clone, Copy, Default)]
pub struct CacheUsage { pub total_input_tokens: i32, pub input_tokens: i32, pub output_tokens: i32, pub cache_creation_input_tokens: i32, pub cache_read_input_tokens: i32, pub cache_creation_5m_input_tokens: i32, pub cache_creation_1h_input_tokens: i32 }
#[derive(Clone, Copy, Default)]
pub struct CacheSimulation { pub cache_creation_input_tokens: i32, pub cache_read_input_tokens: i32, pub cache_creation_5m_input_tokens: i32, pub cache_creation_1h_input_tokens: i32 }
pub struct PromptCacheLookupPoint { pub fingerprint: [u8; 32] }
pub struct PromptCacheProfile { pub lookup_points: Vec<PromptCacheLookupPoint> }
''' + spread + '\n' + amplification + '\nimpl CacheSimulation {\n' + target + '\n}\n' + ratio + '\n' + unit + '\n' + r'''
fn splitmix64(mut v: u64) -> u64 { v = v.wrapping_add(0x9e37_79b9_7f4a_7c15); v = (v ^ (v >> 30)).wrapping_mul(0xbf58_476d_1ce4_e5b9); v = (v ^ (v >> 27)).wrapping_mul(0x94d0_49bb_1331_11eb); v ^ (v >> 31) }
fn main() {
    let mut out = Vec::new();
    let raws = [0, 1, 2, 4096, 9_999, 10_000, 20_000, 56_718, 167_350, 300_000, 650_001];
    let scales = [1.0, 1.6, 2.05, 3.0, 3.5, 0.5];
    let maxsims = [0, 1, 150_000, 300_000, 600_000];
    let jitters = [(0, 0), (12_000, 24_000), (5_000, 20_000), (30_000, 10_000), (0, 100_000)];
    let mins = [0, 10_000, 20_000];
    let candidates = [(0, 0, false), (0, 1, false), (40_000, 0, false), (30_000, 20_000, false), (30_000, 20_000, true), (0, 50_000, true), (500_000, 10, false)];
    let ratios = [0.0, 0.85, 0.9, 0.99, 1.2];
    let mut n = 0u64;
    for &raw in &raws { for &scale in &scales { for &maxsim in &maxsims { for &(jmin, jmax) in &jitters { for &smin in &mins {
        n += 1;
        let seed = splitmix64(n);
        let amp = CacheAmplification::new(scale, maxsim, jmin, jmax, smin, seed);
        let basis = amp.apply(raw);
        let (read, write, hour) = candidates[(n as usize) % candidates.len()];
        let target_ratio = ratios[(n as usize / 7) % ratios.len()];
        let mut fp = [0u8; 32];
        fp[..8].copy_from_slice(&splitmix64(seed ^ 0x55).to_be_bytes());
        let profile = PromptCacheProfile { lookup_points: vec![PromptCacheLookupPoint { fingerprint: fp }] };
        let effective = effective_cache_read_ratio(&profile, target_ratio);
        let sim = CacheSimulation { cache_creation_input_tokens: write, cache_read_input_tokens: read, cache_creation_5m_input_tokens: if hour { 0 } else { write }, cache_creation_1h_input_tokens: if hour { write } else { 0 } };
        let u = sim.to_target_ratio_usage(raw, basis, 7, effective);
        out.push(format!("{{\"raw\":{},\"scale\":{},\"max_simulated\":{},\"jitter_min\":{},\"jitter_max\":{},\"scale_min\":{},\"seed\":{},\"basis\":{},\"read\":{},\"write\":{},\"hour\":{},\"target_ratio\":{},\"fingerprint_seed\":{},\"effective_ratio\":{:?},\"out_input\":{},\"out_read\":{},\"out_write\":{},\"out_5m\":{},\"out_1h\":{},\"out_total\":{}}}",
            raw, scale, maxsim, jmin, jmax, smin, seed, basis, read, write, hour, target_ratio, u64::from_be_bytes(fp[..8].try_into().unwrap()), effective,
            u.input_tokens, u.cache_read_input_tokens, u.cache_creation_input_tokens, u.cache_creation_5m_input_tokens, u.cache_creation_1h_input_tokens, u.total_input_tokens));
    }}}}}
    println!("[{}]", out.join(",\n"));
}
'''
with tempfile.TemporaryDirectory(prefix='k1-amp-golden-') as tmp:
    source, binary = Path(tmp) / 'amp.rs', Path(tmp) / 'amp'
    source.write_text(code)
    subprocess.run(['rustc', '--edition', '2021', '-O', '-C', 'linker=/usr/bin/clang', '-o', str(binary), str(source)], check=True)
    result = subprocess.check_output([str(binary)])
    cases = json.loads(result)
    a.output.write_bytes(result)
    print('source amplification cases:', len(cases))
