#!/usr/bin/env python3
"""Generate normalized golden JSON from metar-taf-parser-mivek for Go parser verification.

Reads internal/weather/testdata/mivek_fixtures.json and writes
internal/weather/testdata/mivek_golden.json. Dev-only script (D-011).
"""

from __future__ import annotations

import importlib.metadata
import json
import re
from pathlib import Path
from typing import Any

from metar_taf_parser.parser.parser import MetarParser, TAFParser

BACKEND_ROOT = Path(__file__).resolve().parent.parent
FIXTURES_PATH = BACKEND_ROOT / "internal" / "weather" / "testdata" / "mivek_fixtures.json"
GOLDEN_PATH = BACKEND_ROOT / "internal" / "weather" / "testdata" / "mivek_golden.json"


def rejoin_taf_lines(raw: str) -> str:
    """Rejoin whitespace-indented continuation lines onto the preceding line."""
    out: list[str] = []
    for line in raw.replace("\r\n", "\n").split("\n"):
        if not line.strip():
            continue
        if (line[0] in (" ", "\t")) and out:
            out[-1] = out[-1] + " " + line.strip()
        else:
            out.append(line.strip())
    return "\n".join(out).rstrip("= \t\r\n")


def strip_metar_prefix(raw: str) -> str:
    """Strip leading METAR/SPECI report keyword and trailing '=' for mivek."""
    cleaned = raw.strip().rstrip("= \t\r\n").strip()
    for prefix in ("METAR ", "SPECI "):
        if cleaned.startswith(prefix):
            return cleaned[len(prefix) :]
    return cleaned


def normalize_wind(w: Any) -> dict[str, Any] | None:
    if w is None:
        return None
    is_vrb = getattr(w, "direction", None) == "VRB"
    return {
        "degrees": None if is_vrb else getattr(w, "degrees", None),
        "is_vrb": is_vrb,
        "speed": getattr(w, "speed", None),
        "gust": getattr(w, "gust", None),
        "min_variation": getattr(w, "min_variation", None),
        "max_variation": getattr(w, "max_variation", None),
        "unit": getattr(w, "unit", None),
    }


def normalize_visibility(vis: Any) -> dict[str, Any] | None:
    if vis is None:
        return None
    dist = getattr(vis, "distance", None)
    dist_str = None if dist is None else str(dist)
    min_dist = getattr(vis, "min_distance", None)
    return {
        "distance_raw": dist_str,
        "min_distance": int(min_dist) if min_dist is not None else None,
        "min_direction": getattr(vis, "min_direction", None),
    }


def normalize_clouds(clouds: Any) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for c in clouds or []:
        qty = getattr(c, "quantity", None)
        ctype = getattr(c, "type", None)
        out.append(
            {
                "cover": qty.name if qty is not None else None,
                "height_ft": getattr(c, "height", None),
                "type": ctype.name if ctype is not None else None,
            }
        )
    return out


def normalize_weather_conditions(wcs: Any) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for wc in wcs or []:
        intensity = getattr(wc, "intensity", None)
        desc = getattr(wc, "descriptive", None)
        phenoms = getattr(wc, "phenomenons", None) or []
        out.append(
            {
                "intensity": intensity.value if intensity is not None else "",
                "descriptor": desc.value if desc is not None else "",
                "phenomena": [p.value for p in phenoms if getattr(p, "value", None)],
            }
        )
    return out


def normalize_wind_shear(ws: Any) -> dict[str, Any] | None:
    if ws is None:
        return None
    return {
        "height_ft": getattr(ws, "height", None),
        "degrees": getattr(ws, "degrees", None),
        "speed": getattr(ws, "speed", None),
        "unit": getattr(ws, "unit", None),
    }


def normalize_taf_temperature(temp: Any) -> dict[str, Any] | None:
    if temp is None:
        return None
    return {
        "temp_c": getattr(temp, "temperature", None),
        "day": getattr(temp, "day", None),
        "hour": getattr(temp, "hour", None),
    }


def normalize_metar_trends(trends: Any) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for tr in trends or []:
        tr_type = getattr(tr, "type", None)
        times: list[str] = []
        for tm in getattr(tr, "times", None) or []:
            ind = getattr(tm, "type", None)
            tval = getattr(tm, "time", None)
            if ind is not None and tval is not None:
                times.append(f"{ind.name}{tval.hour:02d}{tval.minute:02d}")
        wcs = getattr(tr, "weather_conditions", None) or []
        out.append(
            {
                "kind": tr_type.name if tr_type is not None else None,
                "times": times,
                "wind": normalize_wind(getattr(tr, "wind", None)),
                "visibility": normalize_visibility(getattr(tr, "visibility", None)),
                "cavok": bool(getattr(tr, "cavok", False)),
                "clouds": normalize_clouds(getattr(tr, "clouds", None)),
                "vertical_visibility_ft": getattr(tr, "vertical_visibility", None),
                "weather_count": len(wcs),
                "weather": normalize_weather_conditions(wcs),
            }
        )
    return out


def parse_metar_entry(item: dict[str, str]) -> dict[str, Any]:
    raw = item["raw"]
    try:
        m = MetarParser().parse(strip_metar_prefix(raw))
    except Exception as exc:  # noqa: BLE001
        return {
            "id": item["id"],
            "raw": raw,
            "error": f"{type(exc).__name__}: {exc}",
        }

    tval = getattr(m, "time", None)
    wcs = getattr(m, "weather_conditions", None) or []
    return {
        "id": item["id"],
        "raw": raw,
        "error": None,
        "station": m.station,
        "day": m.day,
        "hour": tval.hour if tval is not None else None,
        "minute": tval.minute if tval is not None else None,
        "auto": bool(getattr(m, "auto", False)),
        "nil": bool(getattr(m, "nil", False)),
        "corrected": bool(getattr(m, "corrected", False)),
        "nosig": bool(getattr(m, "nosig", False)),
        "cavok": bool(getattr(m, "cavok", False)),
        "wind": normalize_wind(getattr(m, "wind", None)),
        "visibility": normalize_visibility(getattr(m, "visibility", None)),
        "clouds": normalize_clouds(getattr(m, "clouds", None)),
        "vertical_visibility_ft": getattr(m, "vertical_visibility", None),
        "weather_count": len(wcs),
        "weather": normalize_weather_conditions(wcs),
        "wind_shear": normalize_wind_shear(getattr(m, "wind_shear", None)),
        "temp_c": getattr(m, "temperature", None),
        "dewpoint_c": getattr(m, "dew_point", None),
        "altimeter_hpa": getattr(m, "altimeter", None),
        "rvr_count": len(getattr(m, "runways_info", None) or []),
        "trends": normalize_metar_trends(getattr(m, "trends", None)),
    }


def normalize_taf_validity(val: Any) -> dict[str, Any] | None:
    if val is None:
        return None
    return {
        "start_day": getattr(val, "start_day", None),
        "start_hour": getattr(val, "start_hour", None),
        "start_minute": getattr(val, "start_minutes", None),
        "end_day": getattr(val, "end_day", None),
        "end_hour": getattr(val, "end_hour", None),
    }


def normalize_taf_trends(trends: Any) -> list[dict[str, Any]]:
    out: list[dict[str, Any]] = []
    for tr in trends or []:
        tr_type = getattr(tr, "type", None)
        prob = getattr(tr, "probability", None)
        kind = tr_type.name if tr_type is not None else None
        if prob is not None and kind == "TEMPO":
            kind = f"PROB{prob} TEMPO"
        elif prob is not None and kind == "PROB":
            kind = f"PROB{prob}"
        wcs = getattr(tr, "weather_conditions", None) or []
        out.append(
            {
                "kind": kind,
                "probability": prob,
                "validity": normalize_taf_validity(getattr(tr, "validity", None)),
                "wind": normalize_wind(getattr(tr, "wind", None)),
                "visibility": normalize_visibility(getattr(tr, "visibility", None)),
                "cavok": bool(getattr(tr, "cavok", False)),
                "clouds": normalize_clouds(getattr(tr, "clouds", None)),
                "vertical_visibility_ft": getattr(tr, "vertical_visibility", None),
                "weather_count": len(wcs),
                "weather": normalize_weather_conditions(wcs),
                "wind_shear": normalize_wind_shear(getattr(tr, "wind_shear", None)),
            }
        )
    return out


def parse_taf_entry(item: dict[str, str]) -> dict[str, Any]:
    raw = item["raw"]
    rejoined = rejoin_taf_lines(raw)
    try:
        t = TAFParser().parse(rejoined)
    except Exception as exc:  # noqa: BLE001
        return {
            "id": item["id"],
            "raw": raw,
            "error": f"{type(exc).__name__}: {exc}",
        }

    tval = getattr(t, "time", None)
    wcs = getattr(t, "weather_conditions", None) or []
    return {
        "id": item["id"],
        "raw": raw,
        "error": None,
        "station": t.station,
        "day": t.day,
        "hour": tval.hour if tval is not None else None,
        "minute": tval.minute if tval is not None else None,
        "amendment": bool(getattr(t, "amendment", False)),
        "corrected": bool(getattr(t, "corrected", False)),
        "canceled": bool(getattr(t, "canceled", False)),
        "validity": normalize_taf_validity(getattr(t, "validity", None)),
        "cavok": bool(getattr(t, "cavok", False)),
        "wind": normalize_wind(getattr(t, "wind", None)),
        "visibility": normalize_visibility(getattr(t, "visibility", None)),
        "clouds": normalize_clouds(getattr(t, "clouds", None)),
        "vertical_visibility_ft": getattr(t, "vertical_visibility", None),
        "weather_count": len(wcs),
        "weather": normalize_weather_conditions(wcs),
        "wind_shear": normalize_wind_shear(getattr(t, "wind_shear", None)),
        "max_temperature": normalize_taf_temperature(getattr(t, "max_temperature", None)),
        "min_temperature": normalize_taf_temperature(getattr(t, "min_temperature", None)),
        "trends": normalize_taf_trends(getattr(t, "trends", None)),
    }


def main() -> None:
    fixtures = json.loads(FIXTURES_PATH.read_text(encoding="utf-8"))
    version = importlib.metadata.version("metar-taf-parser-mivek")
    golden = {
        "mivek_version": version,
        "anchor_utc": fixtures["anchor_utc"],
        "metars": [parse_metar_entry(item) for item in fixtures["metars"]],
        "tafs": [parse_taf_entry(item) for item in fixtures["tafs"]],
    }
    # Ensure no Austrian LO* station codes appear in synthetic fixtures.
    serialized = json.dumps(golden, indent=2, sort_keys=False) + "\n"
    if re.search(r'"station":\s*"LO[A-Z0-9]{2}"', serialized):
        raise ValueError("Refusing to write real Austrian LO* station code to synthetic golden fixture")
    GOLDEN_PATH.write_text(serialized, encoding="utf-8")
    print(f"Wrote {GOLDEN_PATH} ({len(golden['metars'])} METARs, {len(golden['tafs'])} TAFs, mivek {version})")


if __name__ == "__main__":
    main()
