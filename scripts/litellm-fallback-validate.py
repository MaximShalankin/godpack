#!/usr/bin/env python3
"""Validate LiteLLM fallback graph.

Checks ~/.godpack-services/litellm.yaml (or a scratch copy):
  - every fallback source/target is a model_name in model_list;
  - duplicate deployments (key pool) agree on capabilities;
  - fallback never downgrades capabilities (vision and co.);
  - fallback graph has no cycles.

Capabilities are declared in model_info.godpack_capabilities. When the key
is absent, defaults are text+tools plus vision if model_info.supports_vision
is true. Vision models must opt in explicitly (Gemini translation route).

Exit codes: 0 — ok, 1 — validation errors, 2 — bad usage/file.
No secrets are read or printed (keys stay as os.environ/... references).
"""
import sys

try:
    import yaml
except ImportError:  # pragma: no cover - env-specific
    sys.stderr.write("ERROR: PyYAML не найден. Запускайте интерпретатором LiteLLM:\n"
        "  ~/.venvs/litellm/bin/python scripts/litellm-fallback-validate.py <yaml>\n"
        "или задайте LITELLM_PYTHON.\n"
    )
    sys.exit(2)

DEFAULT_CAPS = ["text", "tools"]


def load(path):
    try:
        with open(path, encoding="utf-8") as f:
            data = yaml.safe_load(f)
    except FileNotFoundError:
        sys.stderr.write("ERROR: нет файла %s\n" % path)
        sys.exit(2)
    except yaml.YAMLError as e:
        sys.stderr.write("ERROR: YAML не разобран: %s\n" % e)
        sys.exit(2)
    if not isinstance(data, dict):
        sys.stderr.write("ERROR: верхний уровень YAML — не mapping\n")
        sys.exit(2)
    return data


def deployment_caps(dep):
    params = dep.get("litellm_params") or {}
    info = dep.get("model_info") or {}
    declared = info.get("godpack_capabilities")
    if declared is not None:
        if not isinstance(declared, list) or not all(isinstance(x, str) for x in declared):
            return None, "model_info.godpack_capabilities должен быть списком строк"
        return {x.strip().lower() for x in declared if x.strip()}, None
    caps = set(DEFAULT_CAPS)
    if info.get("supports_vision") is True:
        caps.add("vision")
    # supports_vision может прийти из litellm_params (нативный passthrough)
    if params.get("supports_vision") is True:
        caps.add("vision")
    return caps, None


def collect(models):
    groups = {}
    errors = []
    for idx, dep in enumerate(models):
        if not isinstance(dep, dict):
            errors.append("model_list[%d]: не mapping" % idx)
            continue
        name = dep.get("model_name")
        if not name:
            errors.append("model_list[%d]: нет model_name" % idx)
            continue
        params = dep.get("litellm_params") or {}
        if not params.get("model"):
            errors.append("model %r: litellm_params.model пуст" % name)
        caps, err = deployment_caps(dep)
        if err:
            errors.append("model %r: %s" % (name, err))
            continue
        groups.setdefault(name, []).append(caps)
    return groups, errors


def group_caps(groups, name, errors):
    caps_list = groups.get(name) or []
    if not caps_list:
        return None
    first = caps_list[0]
    for other in caps_list[1:]:
        if other != first:
            errors.append("pool %r: deployments с одним model_name объявляют разные "
                "возможности %s vs %s" % (name, sorted(first), sorted(other))
            )
    return first


def parse_fallbacks(router):
    raw = (router or {}).get("fallbacks")
    if raw is None:
        return [], []
    if not isinstance(raw, list):
        return [], ["router_settings.fallbacks должен быть списком"]
    edges = []
    errors = []
    seen = set()
    for i, item in enumerate(raw):
        if not isinstance(item, dict) or len(item) != 1:
            errors.append("router_settings.fallbacks[%d]: ожидался mapping из одной пары" % i)
            continue
        (src, targets), = item.items()
        if src in seen:
            errors.append("router_settings.fallbacks: источник %r объявлен дважды" % src)
        seen.add(src)
        if isinstance(targets, str):
            targets = [targets]
        if not isinstance(targets, list) or not targets:
            errors.append("router_settings.fallbacks[%r]: пустой/некорректный список целей" % src)
            continue
        for t in targets:
            if not isinstance(t, str) or not t.strip():
                errors.append("router_settings.fallbacks[%r]: цель не строка" % src)
                continue
            edges.append((src, t.strip()))
    return edges, errors


def find_cycle(edges):
    graph = {}
    for a, b in edges:
        graph.setdefault(a, []).append(b)
    state = {}  # 0=visiting, 1=done

    def dfs(node, stack):
        state[node] = 0
        for nxt in graph.get(node, []):
            if state.get(nxt) == 0:
                return stack + [nxt]
            if state.get(nxt) is None:
                found = dfs(nxt, stack + [nxt])
                if found:
                    return found
        state[node] = 1
        return None

    for node in graph:
        if state.get(node) is None:
            found = dfs(node, [node])
            if found:
                return found
    return None


def main(argv):
    args = [a for a in argv[1:] if a not in ("-q", "--quiet")]
    quiet = "-q" in argv[1:] or "--quiet" in argv[1:]
    if len(args) != 1:
        sys.stderr.write("usage: %s <litellm.yaml> [-q]\n" % argv[0])
        return 2
    data = load(args[0])
    models = data.get("model_list") or []
    if not isinstance(models, list):
        sys.stderr.write("ERROR: model_list — не список\n")
        return 2
    router = data.get("router_settings") or {}
    if not isinstance(router, dict):
        sys.stderr.write("ERROR: router_settings — не mapping\n")
        return 2

    groups, errors = collect(models)
    edges, edge_errors = parse_fallbacks(router)
    errors.extend(edge_errors)

    pools = {name: len(caps) for name, caps in groups.items() if len(caps) > 1}
    caps_by_name = {}
    for name in groups:
        caps_by_name[name] = group_caps(groups, name, errors)

    for src, dst in edges:
        if src not in groups:
            errors.append("fallback: источник %r отсутствует в model_list" % src)
            continue
        if dst not in groups:
            errors.append("fallback %s → %s: цель отсутствует в model_list" % (src, dst))
            continue
        src_caps = caps_by_name.get(src) or set()
        dst_caps = caps_by_name.get(dst) or set()
        missing = src_caps - dst_caps
        if missing:
            errors.append("fallback %s → %s понижает возможности: цель не умеет %s"
                % (src, dst, ", ".join(sorted(missing)))
            )

    cycle = find_cycle(edges)
    if cycle:
        errors.append("fallback: цикл %s" % " → ".join(cycle))

    if errors:
        for e in errors:
            sys.stderr.write("ERROR: %s\n" % e)
        return 1

    if not quiet:
        print("fallback graph ok: models=%d pools=%s edges=%d"
            % (len(groups), ",".join("%s×%d" % (k, v) for k, v in sorted(pools.items())) or "-", len(edges))
        )
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
