"""Extract readable text from an uploaded document.

Runs inside a throwaway sandbox (no network). Usage:
    extract.py INPUT OUTPUT
Writes the text to OUTPUT and prints one JSON line with metadata.
"""
import json
import os
import sys

MAX_CHARS = 400_000
MAX_ROWS = 2000


def decode(raw):
    for enc in ("utf-8-sig", "gb18030"):
        try:
            return raw.decode(enc)
        except UnicodeDecodeError:
            pass
    import chardet
    guess = chardet.detect(raw[:200_000]).get("encoding") or "utf-8"
    return raw.decode(guess, errors="replace")


def pdf(path):
    import pdfplumber
    parts = []
    with pdfplumber.open(path) as doc:
        n = len(doc.pages)
        for i, page in enumerate(doc.pages):
            parts.append(f"--- 第 {i + 1} 页 ---\n" + (page.extract_text() or ""))
            if sum(map(len, parts)) > MAX_CHARS:
                break
    text = "\n\n".join(parts)
    info = f"PDF，{n} 页"
    if len(text.replace("-", "").strip()) < 20 * max(1, n) // 4:
        info += "；几乎没有可提取的文字，可能是扫描件"
    return text, info


def docx(path):
    import docx as d
    doc = d.Document(path)
    out = [p.text for p in doc.paragraphs]
    for ti, table in enumerate(doc.tables):
        out.append(f"\n[表格 {ti + 1}]")
        for row in table.rows:
            out.append(" | ".join(c.text.strip() for c in row.cells))
    return "\n".join(out), f"Word 文档，{len(doc.paragraphs)} 段，{len(doc.tables)} 个表格"


def xlsx(path):
    import openpyxl
    wb = openpyxl.load_workbook(path, read_only=True, data_only=True)
    out = []
    for ws in wb.worksheets:
        out.append(f"--- 工作表：{ws.title} ---")
        for i, row in enumerate(ws.iter_rows(values_only=True)):
            if i >= MAX_ROWS:
                out.append(f"……（只取前 {MAX_ROWS} 行）")
                break
            out.append(",".join("" if v is None else str(v) for v in row))
    return "\n".join(out), f"Excel 表格，{len(wb.worksheets)} 个工作表"


def xls(path):
    import xlrd
    book = xlrd.open_workbook(path)
    out = []
    for sh in book.sheets():
        out.append(f"--- 工作表：{sh.name} ---")
        for i in range(min(sh.nrows, MAX_ROWS)):
            out.append(",".join(str(v) for v in sh.row_values(i)))
    return "\n".join(out), f"Excel 表格，{book.nsheets} 个工作表"


def html(path):
    from bs4 import BeautifulSoup
    soup = BeautifulSoup(decode(open(path, "rb").read()), "lxml")
    for t in soup(["script", "style", "noscript"]):
        t.decompose()
    return soup.get_text("\n", strip=True), "网页"


def main():
    src, dst = sys.argv[1], sys.argv[2]
    ext = os.path.splitext(src)[1].lower()
    handlers = {".pdf": pdf, ".docx": docx, ".xlsx": xlsx, ".xlsm": xlsx, ".xls": xls, ".html": html, ".htm": html}
    try:
        if ext in handlers:
            text, info = handlers[ext](src)
        else:
            raw = open(src, "rb").read()
            if b"\x00" in raw[:8000]:
                raise ValueError("不是文字文件，也不是支持的文档格式")
            text, info = decode(raw), "文本"
    except Exception as e:  # report, do not crash
        print(json.dumps({"ok": False, "error": f"{type(e).__name__}: {e}"[:300]}, ensure_ascii=False))
        return
    truncated = len(text) > MAX_CHARS
    with open(dst, "w", encoding="utf-8") as f:
        f.write(text[:MAX_CHARS])
    print(json.dumps({"ok": True, "info": info, "chars": len(text), "truncated": truncated}, ensure_ascii=False))


main()
