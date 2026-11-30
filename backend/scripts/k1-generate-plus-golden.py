#!/usr/bin/env python3
"""Compile unchanged Rust Plus primitives for deterministic stage comparisons."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile

p = argparse.ArgumentParser(description=__doc__)
p.add_argument('--source', type=Path, required=True)
p.add_argument('--output', type=Path, required=True)
a = p.parse_args()
commit = '4865c65751565946c788eeb094beac05afa93f13'
src = subprocess.check_output(['git', 'show', commit + ':src/anthropic/prefix_tool_plus_shaping.rs'], cwd=a.source, text=True)

def function(name):
 pos = src.index('fn ' + name + '(')
 end = src.index('{', pos)
 depth, i = 1, end + 1
 while depth:
  depth += (src[i] == '{') - (src[i] == '}')
  i += 1
 return src[pos:i]

code = '''#[derive(Clone,Copy)] struct UsageFieldShaping{multiplier:f64,jitter_ratio:f64,min_tokens:i32,max_tokens:i32,max_jitter_tokens:i32}
#[derive(Clone,Copy)] struct CacheUsage{input_tokens:i32,output_tokens:i32,cache_read_input_tokens:i32,cache_creation_input_tokens:i32,cache_creation_5m_input_tokens:i32,cache_creation_1h_input_tokens:i32}
#[derive(Clone,Copy)] enum SuppressedCreationTarget{Input,CacheRead,Drop}
'''
for name in ['scale', 'effective_max', 'bound_cache_field', 'rescale_creation_breakdown', 'redirect_suppressed_creation', 'unit', 'splitmix64']:
 code += function(name) + '\n'
code += '''fn main(){println!("[");let mut first=true;
 for seed in 1..=16u64{for value in [1,37,1004,20972,84008,650001]{for profile in 0..4{for target in 0..3{
 let f=match profile{0=>UsageFieldShaping{multiplier:1.0,jitter_ratio:0.0,min_tokens:0,max_tokens:0,max_jitter_tokens:0},1=>UsageFieldShaping{multiplier:4.2,jitter_ratio:0.05,min_tokens:32,max_tokens:400000,max_jitter_tokens:30000},2=>UsageFieldShaping{multiplier:0.25,jitter_ratio:0.1,min_tokens:16,max_tokens:10000,max_jitter_tokens:1000},_=>UsageFieldShaping{multiplier:0.0,jitter_ratio:0.0,min_tokens:10,max_tokens:100,max_jitter_tokens:25}};
 let amplified=scale(value,f,seed);let mut bounded=amplified;bound_cache_field(&mut bounded,f,seed^0x510e527fade682d1);
 let mut u=CacheUsage{input_tokens:17,output_tokens:19,cache_read_input_tokens:31,cache_creation_input_tokens:value,cache_creation_5m_input_tokens:value*3/5,cache_creation_1h_input_tokens:value-value*3/5};rescale_creation_breakdown(&mut u,value);u.cache_creation_input_tokens=bounded;rescale_creation_breakdown(&mut u,value);
 let allowed=amplified/3;let before=CacheUsage{cache_creation_input_tokens:amplified,..u};let mut controlled=CacheUsage{input_tokens:u.input_tokens+amplified-allowed,cache_creation_input_tokens:allowed,..u};let t=match target{0=>SuppressedCreationTarget::Input,1=>SuppressedCreationTarget::CacheRead,_=>SuppressedCreationTarget::Drop};redirect_suppressed_creation(&mut controlled,before,t);
 if !first{println!(",");}first=false;
 print!("{{\\"seed\\":{},\\"value\\":{},\\"profile\\":{},\\"target\\":{},\\"amplified\\":{},\\"bounded\\":{},\\"five\\":{},\\"hour\\":{},\\"redirect_input\\":{},\\"redirect_read\\":{},\\"allowed\\":{}}}",seed,value,profile,target,amplified,bounded,u.cache_creation_5m_input_tokens,u.cache_creation_1h_input_tokens,controlled.input_tokens,controlled.cache_read_input_tokens,allowed);
 }}}}println!("\\n]");}
'''
with tempfile.TemporaryDirectory(prefix='k1-plus-golden-') as tmp:
 source, binary = Path(tmp) / 'plus.rs', Path(tmp) / 'plus'
 source.write_text(code)
 subprocess.run(['rustc', '-C', 'linker=/usr/bin/clang', '-o', str(binary), str(source)], check=True)
 result = subprocess.check_output([str(binary)])
 assert len(json.loads(result)) == 1152
 a.output.write_bytes(result)
 print('source Plus primitive cases:', len(json.loads(result)))
