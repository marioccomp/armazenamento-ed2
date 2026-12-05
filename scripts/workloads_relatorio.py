#!/usr/bin/env python3
"""Workloads simples usados na seção de resultados do relatório.

Gera dois workloads (nada é versionado: tudo vai para uma pasta temporária),
compila o engine uma vez e roda cada workload com `engine run` (o que o run.sh
executa depois de compilar) em DOIS processos seguidos no mesmo --data-dir
(o segundo só lê e confere o que o primeiro gravou), confere cada resposta
contra um modelo em Python (dict) e imprime tempo, pico de memória (RSS) e
tamanho do data.log.

    python3 scripts/workloads_relatorio.py

  W1 "misto": 50 mil operações (60% put, 25% get, 13% delete, 2% verify) sobre
     5 mil chaves, valores de 0 a 200 bytes, com Unicode e escapes.
  W2 "valores grandes": 64 puts de 1 MiB a 4 MiB sobre 16 chaves (sobrescritas),
     gets de todas as chaves e um verify.

Só biblioteca padrão. Rodar no Linux/WSL, na raiz do repositório.
"""
import json
import os
import random
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ENGINE = os.path.join(ROOT, "bin", "engine")

# O engine é lançado por um Python auxiliar pequeno: no Linux, o fork copia a
# memória de quem lança, e o ru_maxrss do filho herdaria a deste script (que
# guarda o modelo com centenas de MB de valores). Assim a medida é só do engine.
MEASURE = """
import os, subprocess, sys
p = subprocess.Popen(sys.argv[1:])
_, status, usage = os.wait4(p.pid, 0)
print(os.waitstatus_to_exitcode(status), usage.ru_maxrss)
"""


def gen_misto(rng):
    keys = [rng.randrange(2**64) for _ in range(5000)]
    keys[0], keys[1] = 0, 2**64 - 1
    alfabeto = "abcxyz áéçã 日本 😀 \"\\\n\t<&>"
    ops = []
    for i in range(1, 50001):
        k = rng.choice(keys)
        r = rng.random()
        if r < 0.60:
            v = "".join(rng.choice(alfabeto) for _ in range(rng.randint(0, 200)))
            ops.append({"id": i, "op": "put", "key": k, "value": v})
        elif r < 0.85:
            ops.append({"id": i, "op": "get", "key": k})
        elif r < 0.98:
            ops.append({"id": i, "op": "delete", "key": k})
        else:
            ops.append({"id": i, "op": "verify"})
    return ops


def gen_grandes(rng):
    ops = []
    i = 0
    for n in range(64):
        i += 1
        size = rng.randint(1 << 20, 4 << 20)
        ch = "abcdefghijklmnop"[n % 16]
        ops.append({"id": i, "op": "put", "key": n % 16, "value": ch * size})
    for k in range(16):
        i += 1
        ops.append({"id": i, "op": "get", "key": k})
    i += 1
    ops.append({"id": i, "op": "verify"})
    return ops


def expected(ops, model):
    """Respostas esperadas, atualizando o modelo (dict) como o engine faria."""
    out = []
    for op in ops:
        kind, k = op["op"], op.get("key")
        if kind == "put":
            model[k] = op["value"]
            out.append({"id": op["id"], "status": "ok"})
        elif kind == "get":
            if k in model:
                out.append({"id": op["id"], "status": "ok", "value": model[k]})
            else:
                out.append({"id": op["id"], "status": "not_found"})
        elif kind == "delete":
            existed = model.pop(k, None) is not None
            out.append({"id": op["id"], "status": "ok" if existed else "not_found"})
        else:
            out.append({"id": op["id"], "status": "ok"})
    return out


def run_once(tmp, name, ops, model, data_dir):
    inp = os.path.join(tmp, name + ".jsonl")
    outp = os.path.join(tmp, name + ".out.jsonl")
    with open(inp, "w", encoding="utf-8") as f:
        for op in ops:
            f.write(json.dumps(op, ensure_ascii=False) + "\n")
    want = expected(ops, model)
    t0 = time.perf_counter()
    res = subprocess.run(
        [sys.executable, "-c", MEASURE, ENGINE, "run",
         "--data-dir", data_dir, "--input", inp, "--output", outp],
        check=True, capture_output=True, text=True)
    elapsed = time.perf_counter() - t0  # inclui ~20 ms de partida do Python auxiliar
    code, rss_kib = (int(x) for x in res.stdout.split())
    if code != 0:
        raise SystemExit(f"{name}: engine run saiu com {code}: {res.stderr}")
    with open(outp, encoding="utf-8") as f:
        got = [json.loads(line) for line in f if line.strip()]
    wrong = sum(1 for a, b in zip(got, want) if a != b) + abs(len(got) - len(want))
    return {
        "ops": len(ops),
        "segundos": round(elapsed, 2),
        "erradas": wrong,
        "rss_pico_mib": round(rss_kib / 1024, 1),
        "entrada_mib": round(os.path.getsize(inp) / 2**20, 1),
        "data_log_mib": round(os.path.getsize(os.path.join(data_dir, "data.log")) / 2**20, 1),
    }


def reads_only(model, first_id):
    ops = [{"id": first_id + n, "op": "get", "key": k} for n, k in enumerate(sorted(model))]
    ops.append({"id": first_id + len(ops), "op": "verify"})
    return ops


def main():
    # Compila uma vez antes, para o tempo medido ser só o do engine.
    subprocess.run(["go", "build", "-o", ENGINE, "./cmd/engine"],
                   cwd=ROOT, check=True)
    ok = True
    with tempfile.TemporaryDirectory() as tmp:
        for name, gen, seed in (("W1-misto", gen_misto, 1), ("W2-grandes", gen_grandes, 2)):
            rng = random.Random(seed)
            data_dir = os.path.join(tmp, name + "-dados")
            model = {}
            ops = gen(rng)
            r1 = run_once(tmp, name + "-a", ops, model, data_dir)
            r2 = run_once(tmp, name + "-b", reads_only(model, len(ops) + 1), model, data_dir)
            for etapa, r in (("1º processo", r1), ("2º processo (só leitura)", r2)):
                print(f"{name} {etapa}: {json.dumps(r, ensure_ascii=False)}")
                ok = ok and r["erradas"] == 0
    print("RESULTADO:", "todas as respostas conferem com o modelo" if ok else "HÁ RESPOSTAS ERRADAS")
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
