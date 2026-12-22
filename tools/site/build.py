# Builds the website's home page (site/index.html) from tools/site/template.html,
# the "What it does" part of README.md (the feature index), the LinuxGSM game list
# (internal/apps/lgsm_games.go) and the page's own FAQ (for the FAQPage data).
# Usage: python tools/site/build.py        (from anywhere; standard library only)
import html, json, pathlib, re

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
GH = 'https://github.com/zaimzamzuri/project-own/blob/main/'

# The case each part of the README makes, in one line (the details come from the README).
SELL = {
    'Setup and packages': 'One line on a fresh server, a guided wizard in the browser, and nothing installed that you didn\'t pick.',
    'Sites': 'Every site in a room of its own: its own Linux user, PHP version, database, certificate and limits.',
    'Load balancers': 'One address in front of up to 16 servers, built by a guide that proves it works before you rely on it.',
    'Optimize': 'The tune-ups a WordPress or PHP expert would make, each explained, each undoable.',
    'Node.js, Python, Ruby, Bun, Deno, Go, Java, bots and one-click PHP apps': 'Apps in eight kinds at the version each needs, kept running, and WordPress or Nextcloud in one click.',
    'Deploy from Git': 'Push and it\'s live, built as the site\'s own user; a bad release is one click from undone.',
    'SFTP and databases': 'Upload with any SFTP app; MariaDB, PostgreSQL and Valkey kept inside the server, a user per database.',
    'Backups, offsite copies and recovery': 'Encrypted backups you can bring back, even after a break-in or a lost server.',
    'Email': 'Mailboxes at your own domain, signed so mail arrives, with a spam filter that learns and webmail.',
    'Apps': 'Photos, files, passwords, Git and more, each at its own address with HTTPS, checked for room first.',
    'Game servers': 'Minecraft and 126 more dedicated servers, ports opened for you, backed up without kicking anyone.',
    'Remote access': 'A server at home or in an office, online with no port forwarding.',
    'Firewall and security tools': 'Closed by default, a firewall that undoes a lock-out, and guards against password guessers and malware.',
    'Moving in from cPanel': 'Sites, databases and email come over from a cPanel backup, passwords and all.',
    'AI assistants (MCP)': 'Let Claude or another assistant read the logs and run Doctor with you, on your terms.',
    'People, the API, Doctor and updates': 'A team with the right access, an API for everything, a check-up with the fix, and updates that undo themselves.',
    'Project OWN Desktop': 'The same server on your Windows PC or Mac, or a spare laptop turned into a host as it is.',
}
SHORT = {'Node.js, Python, Ruby, Bun, Deno, Go, Java, bots and one-click PHP apps': 'Apps, runtimes and bots'}


def slug(s):
    s = re.sub(r'<[^>]+>', '', s)
    s = re.sub(r'[`*()]', '', s.lower())
    return re.sub(r'[^a-z0-9]+', '-', s).strip('-')


def link_url(url):
    if url.startswith('http'):
        return url
    if url.startswith('#'):
        return 'https://github.com/zaimzamzuri/project-own#' + url[1:]
    return GH + url


def inline(t):
    t = html.escape(t, quote=False)
    codes = []

    def keep(m):
        codes.append(m.group(1))
        return f'\u0000{len(codes) - 1}\u0000'
    t = re.sub(r'`([^`]+)`', keep, t)
    t = re.sub(r'\[([^\]]+)\]\(([^)]+)\)', lambda m: f'<a href="{link_url(m.group(2))}">{m.group(1)}</a>', t)
    t = re.sub(r'\*\*(.+?)\*\*', r'<b>\1</b>', t)
    t = re.sub(r'(?<![\w*])\*(?!\s)(.+?)(?<!\s)\*(?![\w*])', r'<i>\1</i>', t)
    t = re.sub('\u0000(\\d+)\u0000', lambda m: '<code>' + codes[int(m.group(1))] + '</code>', t)
    return t


def indent(s):
    return len(s) - len(s.lstrip(' '))


def blocks(lines):
    """Markdown lines (already dedented) to a list of blocks: ul, ol, table, p."""
    out, i = [], 0
    while i < len(lines):
        ln = lines[i]
        if not ln.strip():
            i += 1
            continue
        s = ln.strip()
        m = re.match(r'(- |\d+\. )', s) if indent(ln) == 0 else None
        if m:
            kind = 'ul' if s.startswith('- ') else 'ol'
            items = []
            while i < len(lines):
                ln = lines[i]
                if not ln.strip():
                    i += 1
                    continue
                if indent(ln) != 0:
                    break
                mm = re.match(r'(- |\d+\. )(.*)', ln)
                if not mm or (kind == 'ul') != mm.group(1).startswith('-'):
                    break
                text, i = mm.group(2), i + 1
                kids = []
                while i < len(lines) and (not lines[i].strip() or indent(lines[i]) > 0):
                    kids.append(lines[i])
                    i += 1
                while kids and not kids[-1].strip():
                    kids.pop()
                cut = min((indent(k) for k in kids if k.strip()), default=0)
                items.append({'text': text, 'kids': blocks([k[cut:] for k in kids])})
            out.append((kind, items))
            continue
        if s.startswith('|'):
            rows = []
            while i < len(lines) and lines[i].strip().startswith('|'):
                cells = [c.strip() for c in lines[i].strip().strip('|').split('|')]
                if not all(re.fullmatch(r':?-+:?', c) for c in cells):
                    rows.append(cells)
                i += 1
            out.append(('table', rows))
            continue
        para = []
        while i < len(lines) and lines[i].strip() and not re.match(r'(- |\d+\. |\|)', lines[i].strip()):
            para.append(lines[i].strip())
            i += 1
        out.append(('p', ' '.join(para)))
    return out


def render_blocks(bs, top=False, ids=None):
    h = []
    for kind, val in bs:
        if kind == 'p':
            h.append(f'<p>{inline(val)}</p>')
        elif kind == 'table':
            head, *rows = val
            h.append('<div class="ix-tw"><table><thead><tr>' + ''.join(f'<th>{inline(c)}</th>' for c in head) + '</tr></thead><tbody>'
                     + ''.join('<tr>' + ''.join(f'<td>{inline(c)}</td>' for c in r) + '</tr>' for r in rows) + '</tbody></table></div>')
        else:
            lis = []
            for it in val:
                attr = ''
                if top:
                    m = re.match(r'\*\*(.+?)\*\*', it['text'])
                    base = slug(m.group(1) if m else it['text'][:48]) or 'feature'
                    fid, k = base, 2
                    while fid in ids:
                        fid, k = f'{base}-{k}', k + 1
                    ids.add(fid)
                    attr = f' id="f-{fid}"'
                lis.append(f'<li{attr}><span class="ix-x">{inline(it["text"])}</span>{render_blocks(it["kids"])}</li>')
            cls = ' class="ix-feats"' if top else ''
            h.append(f'<{kind}{cls}>{"".join(lis)}</{kind}>')
    return ''.join(h)


def features():
    src = (REPO / 'README.md').read_text(encoding='utf-8').replace('\r\n', '\n')
    part = src.split('\n## What it does\n', 1)[1].split('\n## Using it\n', 1)[0]
    mods, ids = [], set()
    for m in re.finditer(r'<details>\s*<summary><b>(.+?)</b>(?::\s*(.+?))?</summary>(.*?)</details>', part, re.S):
        title, point, body = m.group(1).strip(), (m.group(2) or '').strip(), m.group(3)
        body = re.sub(r'^\s*<br>\s*$', '', body, flags=re.M)
        bs = blocks(body.split('\n'))
        keys = []
        for k, v in bs:
            if k == 'ul':
                for it in v:
                    km = re.match(r'\*\*(.+?)\*\*', it['text'])
                    if km:
                        keys.append(re.sub(r'[.:,]$', '', re.sub(r'`', '', km.group(1))))
        body_html = render_blocks(bs, True, ids)
        mods.append({'title': title, 'point': point, 'html': body_html, 'count': body_html.count('<li'), 'keys': keys})
    out, total = [], 0
    for n, mod in enumerate(mods, 1):
        total += mod['count']
        name = SHORT.get(mod['title'], mod['title'])
        chips = ''.join(f'<span>{html.escape(k)}</span>' for k in mod['keys'][:4])
        if len(mod['keys']) > 4:
            chips += f'<span class="more">+{len(mod["keys"]) - 4}</span>'
        sell = SELL.get(mod['title'], mod['point'])
        out.append(
            f'<details class="ix-mod" id="m-{slug(name)}">'
            f'<summary><span class="ix-n">{n:02d}</span>'
            f'<span class="ix-h"><b class="ix-t">{html.escape(name)}</b><span class="ix-p">{html.escape(sell)}</span>'
            f'<span class="ix-k">{chips}</span></span>'
            f'<span class="ix-c"><b>{mod["count"]}</b><span class="o">open</span><span class="c">close</span></span></summary>'
            f'<div class="ix-body"><p class="ix-sum">{inline(mod["point"][:1].upper() + mod["point"][1:])}.</p>{mod["html"]}</div></details>')
    return '\n'.join(out), total, len(mods)


def games():
    src = (REPO / 'internal/apps/lgsm_games.go').read_text(encoding='utf-8')
    names = sorted(set(re.findall(r'Name: "([^"]+)"', src)), key=lambda s: s.lower())
    return ''.join(f'<li>{html.escape(n)}</li>' for n in names), len(names)


def faq_jsonld(page):
    sec = re.search(r'<section[^>]*id="faq".*?</section>', page, re.S).group(0)
    qs = []
    for q, a in re.findall(r'<details><summary>(.*?)</summary>(.*?)</details>', sec, re.S):
        def text(s):
            return html.unescape(re.sub(r'\s+', ' ', re.sub(r'<[^>]+>', '', s))).strip()
        qs.append({'@type': 'Question', 'name': text(q), 'acceptedAnswer': {'@type': 'Answer', 'text': text(a)}})
    return json.dumps({'@context': 'https://schema.org', '@type': 'FAQPage', 'mainEntity': qs}, indent=2, ensure_ascii=False)


def main():
    feats, total, nmods = features()
    glist, gcount = games()
    page = (HERE / 'template.html').read_text(encoding='utf-8')
    page = (page.replace('{{FEATURE_COUNT}}', str(total)).replace('{{MODULE_COUNT}}', str(nmods))
                .replace('{{GAME_COUNT}}', str(gcount)).replace('{{GAMES}}', glist).replace('{{FEATURES}}', feats))
    page = page.replace('{{FAQ_JSONLD}}', faq_jsonld(page))
    left = re.findall(r'\{\{[A-Z_]+\}\}', page)
    assert not left, left
    (REPO / 'site/index.html').write_bytes(page.encode('utf-8'))
    print(f'site/index.html: {len(page.encode("utf-8")) // 1024} KB, {nmods} parts, {total} features, {gcount} games')


if __name__ == '__main__':
    main()
