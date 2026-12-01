#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Regenerate generic k1 conversation-scope fixtures from a fixed Rust checkout."""
import argparse
import json
import os
import re
import subprocess
import tempfile
from pathlib import Path

HEADER = 'use serde_json::{Value,json};\nuse serde::Serialize; use std::time::Duration; use sha2::{Sha256,Digest};use std::io::{self,BufRead};\nconst DEFAULT_PROMPT_CACHE_TTL:Duration=Duration::from_secs(300);const HOUR_PROMPT_CACHE_TTL:Duration=Duration::from_secs(3600);\nstruct CacheBlock{value:Value,tokens:i32,ttl:Option<Duration>,is_message_end:bool}\n#[derive(Serialize)]\nstruct Tool{#[serde(rename="type",skip_serializing_if="Option::is_none")] tool_type:Option<String>,name:String,description:String,input_schema:Value,#[serde(skip_serializing_if="Option::is_none")] max_uses:Option<i32>,#[serde(skip_serializing_if="Option::is_none")] allowed_domains:Option<Value>,#[serde(skip_serializing_if="Option::is_none")] blocked_domains:Option<Value>,#[serde(skip_serializing_if="Option::is_none")]cache_control:Option<Value>}\n#[derive(Serialize)]\nstruct SystemMessage{text:String,#[serde(skip_serializing_if="Option::is_none")]cache_control:Option<Value>}\n#[derive(Serialize)]\nstruct Message{role:String,content:Value}\nstruct MessagesRequest{tool_choice:Value,tools:Option<Vec<Tool>>,system:Option<Vec<SystemMessage>>,messages:Vec<Message>}\n'
DRIVER = 'fn main(){ for line in io::stdin().lock().lines(){let v:Value=serde_json::from_str(&line.unwrap()).unwrap();let system=match &v["system"]{Value::String(s)=>Some(vec![SystemMessage{text:s.clone(),cache_control:None}]),Value::Array(a)=>Some(a.iter().map(|x|SystemMessage{text:x["text"].as_str().unwrap_or("").to_string(),cache_control:x.get("cache_control").cloned().filter(|x|!x.is_null())}).collect()),_=>None};let tools=v["tools"].as_array().map(|a|a.iter().map(|x|Tool{tool_type:x["type"].as_str().map(str::to_string),name:x["name"].as_str().unwrap_or("").to_string(),description:x["description"].as_str().unwrap_or("").to_string(),input_schema:if x["input_schema"].is_object(){x["input_schema"].clone()}else{json!({})},max_uses:x["max_uses"].as_i64().map(|x|x as i32),allowed_domains:x.get("allowed_domains").cloned(),blocked_domains:x.get("blocked_domains").cloned(),cache_control:x.get("cache_control").cloned().filter(|x|!x.is_null())}).collect());let messages=v["messages"].as_array().unwrap().iter().map(|x|Message{role:x["role"].as_str().unwrap_or("").to_string(),content:x["content"].clone()}).collect();let req=MessagesRequest{tool_choice:v["tool_choice"].clone(),tools,system,messages};let seed = if let Some(first)=req.messages.iter().find(|m|m.role=="user"){json!({"system":req.system,"tools":req.tools,"first_user_message":first})}else{json!({"system":req.system,"tools":req.tools,"messages":req.messages})};let scope_canonical=canonicalize_cache_value(&seed);let mut scope_hasher=Sha256::new();scope_hasher.update(b"kiro.rs:anthropic:conversation-id:v1:");scope_hasher.update(scope_canonical.as_bytes());let digest=scope_hasher.finalize();let mut id=[0u8;16];id.copy_from_slice(&digest[..16]);id[6]=(id[6]&0x0f)|0x50;id[8]=(id[8]&0x3f)|0x80;let scope_hex=format!("{:02x?}",id);println!("{}",json!({"body":v,"scope_canonical":scope_canonical,"scope_hex":scope_hex}));}}\n'
FUNCTIONS = ["canonicalize_cache_value", "write_canonical_json", "is_cache_position_key", "is_cache_volatile_key", "is_cache_volatile_id_value", "looks_like_uuid"]

def extract(text, name):
    match = re.search(r"(?:pub(?:\(crate\))? )?fn " + name + r"\b", text)
    if match is None:
        raise ValueError("missing source function " + name)
    start = match.start()
    depth, end = 1, text.index("{", match.end()) + 1
    while depth:
        if text[end] == "{": depth += 1
        elif text[end] == "}": depth -= 1
        end += 1
    return text[start:end]

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("source", type=Path)
    parser.add_argument("--fixture", type=Path, default=Path(__file__).resolve().parents[1] / "internal/service/testdata/k1-high-cache-scope-golden.json")
    args = parser.parse_args()
    source = (args.source / "src/anthropic/prompt_cache.rs").read_text()
    converter = (args.source / "src/anthropic/converter.rs").read_text()
    # Verify the seed/domain/version source remains the reviewed fixed implementation.
    for fragment in ['"first_user_message": first_user_message', 'b"kiro.rs:anthropic:conversation-id:v1:"', '(bytes[6] & 0x0f) | 0x50', '(bytes[8] & 0x3f) | 0x80']:
        if fragment not in converter:
            raise ValueError("conversation scope source drift: " + fragment)
    code = HEADER + "\n".join(extract(source, name) for name in FUNCTIONS) + DRIVER
    cases = json.loads(args.fixture.read_text())
    with tempfile.TemporaryDirectory(prefix="k1-scope-golden-") as temporary:
        root = Path(temporary)
        (root / "src").mkdir()
        (root / "src/main.rs").write_text(code)
        (root / "Cargo.toml").write_text('[package]\nname="k1-scope-golden"\nversion="0.1.0"\nedition="2021"\n[dependencies]\nserde_json="=1.0.148"\nsha2="0.10"\nserde={version="1",features=["derive"]}\n')
        env = os.environ.copy()
        if Path("/usr/bin/cc").exists(): env.setdefault("CARGO_TARGET_AARCH64_APPLE_DARWIN_LINKER", "/usr/bin/cc")
        subprocess.run(["cargo", "build", "--offline", "-j", "2", "--manifest-path", str(root / "Cargo.toml")], check=True, env=env)
        input_text = "".join(json.dumps(row["body"], ensure_ascii=False) + "\n" for row in cases)
        result = subprocess.run([str(root / "target/debug/k1-scope-golden")], input=input_text, text=True, capture_output=True, check=True)
    output = [json.loads(line) for line in result.stdout.split("\n") if line]
    for row in output:
        value = "".join(re.findall("[0-9a-f]{2}", row.pop("scope_hex")))
        row["scope_id"] = "-".join([value[:8],value[8:12],value[12:16],value[16:20],value[20:]])
    args.fixture.write_text(json.dumps(output, ensure_ascii=False, indent=2) + "\n")
    print("generated", len(output), "scope cases")

if __name__ == "__main__": main()
