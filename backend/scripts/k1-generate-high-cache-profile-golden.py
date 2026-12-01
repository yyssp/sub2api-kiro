#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Regenerate k1 high-cache block fixtures from kiro.rs 5b5bfaf4 functions."""
import argparse
import json
import os
import re
import subprocess
import tempfile
from pathlib import Path

FUNCTIONS = ['flatten_cache_blocks', 'append_tool_block', 'append_system_block', 'append_message_blocks', 'append_cache_block', 'extract_prompt_cache_ttl', 'parse_ttl', 'normalize_ttl', 'is_anthropic_billing_header_block', 'canonicalize_cache_value', 'write_canonical_json', 'is_cache_position_key', 'is_cache_volatile_key', 'is_cache_volatile_id_value', 'looks_like_uuid', 'write_hash_chunk']
HEADER = 'use serde_json::{Value,json}; use std::time::Duration; use sha2::{Sha256,Digest};use std::io::{self,BufRead};\nconst DEFAULT_PROMPT_CACHE_TTL:Duration=Duration::from_secs(300);const HOUR_PROMPT_CACHE_TTL:Duration=Duration::from_secs(3600);\nstruct CacheBlock{value:Value,tokens:i32,ttl:Option<Duration>,is_message_end:bool}\nstruct Tool{tool_type:Value,name:String,description:String,input_schema:Value,max_uses:Value,cache_control:Option<Value>}\nstruct SystemMessage{text:String,cache_control:Option<Value>}\nstruct Message{role:String,content:Value}\nstruct MessagesRequest{tool_choice:Value,tools:Option<Vec<Tool>>,system:Option<Vec<SystemMessage>>,messages:Vec<Message>}\n'
MAIN = 'fn main(){ for line in io::stdin().lock().lines(){let v:Value=serde_json::from_str(&line.unwrap()).unwrap();let system=match &v["system"]{Value::String(s)=>Some(vec![SystemMessage{text:s.clone(),cache_control:None}]),Value::Array(a)=>Some(a.iter().map(|x|SystemMessage{text:x["text"].as_str().unwrap_or("").to_string(),cache_control:x.get("cache_control").cloned().filter(|x|!x.is_null())}).collect()),_=>None};let tools=v["tools"].as_array().map(|a|a.iter().map(|x|Tool{tool_type:x["type"].clone(),name:x["name"].as_str().unwrap_or("").to_string(),description:x["description"].as_str().unwrap_or("").to_string(),input_schema:x["input_schema"].clone(),max_uses:x["max_uses"].clone(),cache_control:x.get("cache_control").cloned().filter(|x|!x.is_null())}).collect());let messages=v["messages"].as_array().unwrap().iter().map(|x|Message{role:x["role"].as_str().unwrap_or("").to_string(),content:x["content"].clone()}).collect();let req=MessagesRequest{tool_choice:v["tool_choice"].clone(),tools,system,messages};let mut h=Sha256::new();let mut cumulative=0;let mut rows=vec![];for b in flatten_cache_blocks(&req){let c=canonicalize_cache_value(&b.value);write_hash_chunk(&mut h,&c);cumulative+=b.tokens;rows.push(json!({"canonical":c,"tokens":b.tokens,"cumulative":cumulative,"ttl":b.ttl.map(|x|x.as_secs()),"message_end":b.is_message_end,"fingerprint":format!("{:x}",h.clone().finalize())}));} println!("{}",json!({"body":v,"blocks":rows}));}}\n'

def extract(text, name):
    match = re.search(r"(?:pub(?:\(crate\))? )?fn " + name + r"\b", text)
    if match is None:
        raise ValueError("missing source function: " + name)
    start = match.start()
    brace = text.index("{", match.end())
    depth, end = 1, brace + 1
    while depth:
        if text[end] == "{": depth += 1
        elif text[end] == "}": depth -= 1
        end += 1
    return text[start:end]

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("source", type=Path, help="fixed kiro.rs checkout")
    parser.add_argument("--fixture", type=Path, default=Path(__file__).resolve().parents[1] / "internal/service/testdata/k1-high-cache-profile-golden.json")
    args = parser.parse_args()
    prompt = (args.source / "src/anthropic/prompt_cache.rs").read_text()
    token = (args.source / "src/token.rs").read_text()
    token_code = "mod token {" + extract(token, "is_non_western_char") + extract(token, "count_tokens") + "}"
    # Header's token module is replaced with the fixed checkout on each run.
    header = HEADER
    code = header + token_code + "\n" + "\n".join(extract(prompt, name) for name in FUNCTIONS) + MAIN
    cases = json.loads(args.fixture.read_text())
    with tempfile.TemporaryDirectory(prefix="k1-profile-golden-") as temporary:
        root = Path(temporary)
        (root / "src").mkdir()
        (root / "src/main.rs").write_text(code)
        (root / "Cargo.toml").write_text('[package]\nname="k1-profile-golden"\nversion="0.1.0"\nedition="2021"\n[dependencies]\nserde_json="=1.0.148"\nsha2="0.10"\n')
        env = os.environ.copy()
        if os.name == "posix" and Path("/usr/bin/cc").exists():
            env.setdefault("CARGO_TARGET_AARCH64_APPLE_DARWIN_LINKER", "/usr/bin/cc")
        subprocess.run(["cargo", "build", "--offline", "-j", "2", "--manifest-path", str(root / "Cargo.toml")], check=True, env=env)
        input_text = "".join(json.dumps(case["body"], ensure_ascii=False) + "\n" for case in cases)
        result = subprocess.run([str(root / "target/debug/k1-profile-golden")], input=input_text, text=True, capture_output=True, check=True)
        output = [json.loads(line) for line in result.stdout.split("\n") if line]
    args.fixture.write_text(json.dumps(output, ensure_ascii=False, indent=2) + "\n")
    print("generated", len(output), "cases", sum(len(case["blocks"]) for case in output), "blocks")

if __name__ == "__main__":
    main()
