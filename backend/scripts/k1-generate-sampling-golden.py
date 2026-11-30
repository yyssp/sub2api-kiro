#!/usr/bin/env python3
"""Generate fixtures with unchanged Rust functions at the pinned source commit."""
import pathlib,subprocess,re,json
import argparse
a=argparse.ArgumentParser();a.add_argument('--source',type=pathlib.Path,required=True);a.add_argument('--output',type=pathlib.Path,required=True);args=a.parse_args()
repo=args.source;commit='4865c65751565946c788eeb094beac05afa93f13'
src=subprocess.check_output(['git','show',commit+':src/anthropic/cache.rs'],cwd=repo,text=True)
def fn(name,start=0):
 pos=src.index('fn '+name+'(',start);end=src.index('{',pos);level=1;i=end+1
 while level:
  if src[i]=='{':level+=1
  elif src[i]=='}':level-=1
  i+=1
 return src[pos:i]
creation=src.index('impl ReportedCacheCreationPolicy');policy=src.index('fn sample_field(')
prefix='''#[derive(Clone,Copy)]enum ReportedUsageFieldMode{Raw,Preserve,SampleMax,SampleTarget}
#[derive(Clone,Copy)]struct ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode,max_tokens:i32,target_tokens:i32,normal_max_multiplier:f64}
#[derive(Clone,Copy)]struct ReportedUsagePathPolicy{input:ReportedUsageFieldPolicy,output:ReportedUsageFieldPolicy,cache_read:ReportedUsageFieldPolicy,cache_creation:ReportedUsageFieldPolicy,final_cache_read_max_tokens:i32,final_cache_read_jitter_min_tokens:i32,final_cache_read_jitter_max_tokens:i32,final_cache_creation_max_tokens:i32,final_cache_creation_jitter_min_tokens:i32,final_cache_creation_jitter_max_tokens:i32}
#[derive(Clone,Copy)]struct CacheUsage{total_input_tokens:i32,input_tokens:i32,output_tokens:i32,cache_creation_input_tokens:i32,cache_read_input_tokens:i32,cache_creation_5m_input_tokens:i32,cache_creation_1h_input_tokens:i32}
#[derive(Clone,Copy)]struct ReportedCacheCreationPolicy{target_tokens:i32,normal_max_multiplier:f64,seed:u64}
struct ReportedCacheUsagePolicy{policy:ReportedUsagePathPolicy,seed:u64}
'''
code=prefix+'\nimpl ReportedCacheCreationPolicy{'+fn('normal_max_tokens',creation)+fn('sample',creation)+fn('random_for_usage',creation)+'}\n'
code+='impl ReportedCacheUsagePolicy{'+fn('sample_field',policy)+fn('random_for_usage',policy)+'}\n'
for name in ['splitmix64','percent_of','sample_in_range']:code+=fn(name)+'\n'
code+='''fn main(){
 let field=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::SampleMax,max_tokens:40000,target_tokens:0,normal_max_multiplier:1.1};
 let preserve=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::Preserve,max_tokens:0,target_tokens:0,normal_max_multiplier:1.1};
 let creation=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::SampleTarget,max_tokens:0,target_tokens:300000,normal_max_multiplier:1.5};
 let policy=ReportedUsagePathPolicy{input:field,output:preserve,cache_read:preserve,cache_creation:creation,final_cache_read_max_tokens:650000,final_cache_read_jitter_min_tokens:23456,final_cache_read_jitter_max_tokens:54321,final_cache_creation_max_tokens:600000,final_cache_creation_jitter_min_tokens:23456,final_cache_creation_jitter_max_tokens:54321};
 println!("[");let mut first=true;
 for seed in 1..=128u64 {for n in [50,1000,39999,40000,40001,120000] {for read in [0,20000] {
 let usage=CacheUsage{total_input_tokens:n+read+10000,input_tokens:n,output_tokens:2000,cache_creation_input_tokens:10000,cache_read_input_tokens:read,cache_creation_5m_input_tokens:6000,cache_creation_1h_input_tokens:4000};
 let p=ReportedCacheUsagePolicy{policy,seed};let input=p.sample_field(field,usage,n,0xa24baed4963ee407).unwrap();
 let c=ReportedCacheCreationPolicy{target_tokens:300000,normal_max_multiplier:1.5,seed};let write=c.sample(usage,10000,read>0);
 if !first{println!(",");}first=false;
 print!("{{\\\"seed\\\":{},\\\"input\\\":{},\\\"read\\\":{},\\\"expected_input\\\":{},\\\"expected_write\\\":{}}}",seed,n,read,input,write);
 }}}println!("\\n]");}'''
p=pathlib.Path('/tmp/sk-source-sampling.rs');p.write_text(code)
subprocess.run(['rustc','-C','linker=/usr/bin/clang','-o','/tmp/sk-source-sampling',str(p)],check=True,capture_output=True)
r=subprocess.check_output(['/tmp/sk-source-sampling']);json.loads(r)
args.output.write_bytes(r)
print('source sampling gold cases',len(json.loads(r)))
