"""Compact per-title glossary, bounded lookahead, and conservative review flags."""
import json
import re

RULES = '''人物与口语硬约束：有明确证据才补「我／你／他／她」；主语不明但中文可省略时就省略（もう行く？→ 要走了吗？）。
区分直呼、自称、谈论第三者。自称自己的名字且身份明确时译「我」；「大叔／前辈」等不是固定说话人。不要靠某一个称呼断定性别或身份。
遇到问答、反问、拒绝，保留谁问谁答、问号和肯否方向：触らないで→别碰；止めないで→别停。不能省掉否定或反转意思。
用自然短句，不逐字直译口头填充词，也不加人物标签、解释、动作或原文没有的粗口。口语强度跟着原句。'''


def read_glossary(path):
    if path.stat().st_size > 16384:
        raise ValueError('术语表文件过大（上限 16 KB）。')
    obj = json.loads(path.read_text(encoding='utf-8-sig'))
    if not isinstance(obj, dict) or set(obj)-{'names','terms','roles'}:
        raise ValueError('术语表只接受 names、terms、roles 三个字段。')

    def plain(value, n):
        if (not isinstance(value, str) or not value.strip() or len(value) > n
                or re.search(r'[<>\x00-\x1f\x7f]',value)):
            raise ValueError('术语表含无效或过长条目。')
        return value.strip()

    result = {}
    for kind in ('names', 'terms'):
        mapping = obj.get(kind, {})
        if not isinstance(mapping, dict) or len(mapping) > 24:
            raise ValueError('names／terms 必须是日语到中文的对照，每组最多 24 条。')
        result[kind] = {plain(k, 40):plain(v, 80) for k,v in mapping.items()}
    roles = obj.get('roles', [])
    if not isinstance(roles, list) or len(roles) > 8:
        raise ValueError('roles 需要是列表，最多 8 条。')
    result['roles'] = [plain(role, 100) for role in roles]
    if len(safe_json(result)) > 1500:
        raise ValueError('为避免翻译请求过大，术语表总内容请控制在 1500 字符以内。')
    return result


def input_ids(prompt):
    # Model input is structured; parse anchored JSON only. Use the final closing
    # marker to avoid cutting off literal tag-like dialogue inside a JSON string.
    match = re.search(r'(?ms)^<input>(.*?)</input>[ \t]*(?:\r?\n|\Z)', prompt)
    if not match:
        return []
    ids = []
    for line in match.group(1).splitlines():
        m = re.match(r'[a-z0-9]{3}\|(\{.*\})\s*$', line.strip())
        if not m:
            continue
        try:
            value = json.loads(m.group(1)).get('id')
            if type(value) is int:
                ids.append(value)
        except (ValueError, AttributeError):
            pass
    return ids


def lookahead(ids, rows):
    """Use only adjacent unpublished JP cues, not the next distant scene."""
    if not ids or min(ids) < 1 or max(ids) > len(rows):
        return []
    last = max(ids)
    prev_end = rows[last-1]['end']
    context = []
    for row in rows[last:last+4]:
        if row['start']-prev_end > 12:
            break
        context.append(row['message'][:85])
        prev_end = row['end']
    return context


def safe_json(value):
    return json.dumps(value,ensure_ascii=False,separators=(',',':')).replace('<','\\u003c').replace('>','\\u003e')


def review_flags(source, translated):
    flags = []
    for i,(a,b) in enumerate(zip(source, translated), 1):
        ja,zh = a['message'].strip(),b['message'].strip()
        tags=[]
        if re.fullmatch(r'(?:お願い[、, ]*)?(?:触らないで|やめないで|止めないで|言わないで|行かないで)(?:ね|よ)?[。！!]*',ja):
            if not re.search(r'不|别|没|勿|莫|\[听不清\]',zh):
                tags.append('否定指令可能漏译')
        if re.search(r'[ぁ-ゖァ-ヶ]{2,}',zh):
            tags.append('中文夹有假名，需确认是否是人名或漏译')
        if not re.search(r'(?:私|僕|俺|あたし|おれ|あなた|あんた|お前|彼女|彼は|彼が)',ja):
            if re.fullmatch(r'(?:彼|他|她)[^，。？?！!]{1,7}[？?]',zh):
                tags.append('疑似给省略的主语补了人称')
        if tags:
            flags.append({'cue':i,'time':a['start'],'reasons':tags})
    return flags


ADULT_GLOSSARY_ENTRIES = [
    ('ヒカル', '小光', '成年女性名；自称名字时按语境译为我或小光'),
    ('ひかる', '小光', '成年女性名；自称名字时按语境译为我或小光'),
    ('おじさん', '大叔/我', '女性称呼成年男性用大叔；男性自称用我或大叔我，禁止译成爷爷'),
    ('パトロール', '巡逻', '不要按近音生造名词'),
    ('歌舞伎町', '歌舞伎町', '地名'),
    ('歌舞劇', '歌舞伎町', '本片地名ASR近音误听，不是演出职业'),
    ('タチンボ', '站街', '街头拉客'),
    ('タッチンボ', '站街', 'タチンボ的ASR变体'),
    ('サチンボ', '站街', 'タチンボ的ASR近音'),
    ('しか勝たん', '才是最棒的', '口语夸赞，不是字面打胜仗'),
    ('パンツ', '内裤/小内裤', '贴身衣物，不可译为长裤、拳头或昆虫'),
    ('おっぱい', '胸/奶子/酥胸', '按当下亲密程度选煽情自然的口语词，禁译成医学词或牛奶'),
    ('乳首', '乳头/敏感点', '亲密部位，贴合口语挑逗语气'),
    ('お尻', '屁股/翘臀', '用自然撩人的口语'),
    ('太もも', '大腿内侧/大腿', '口语表达'),
    ('おまんこ', '小穴/下面', '亲密场景直白或撩人口语，不可翻成生硬医学名词'),
    ('まんこ', '小穴/下面', '亲密场景口语，不译医学词'),
    ('ちんぽ', '肉棒/那里', '亲密场景口语，不译医学词'),
    ('おちんちん', '肉棒/那里', '亲密场景口语，不译医学词'),
    ('気持ちいい', '好舒服/爽死了/受不了', '亲密快感表达，措辞需有情欲感染力，禁止翻成“心情很好/非常舒适”'),
    ('気持ちよすぎ', '太舒服了/要爽死了', '强烈快感，语气煽情饱满'),
    ('いく', '要去了/要到了/去', '亲密或高潮语境必译“要去了/要到了/要泄了”，仅明确出行语境译“去/走”'),
    ('行く', '要去了/要到了/去', '结合语境消歧：亲密互动时绝不可译成“出门/去学校/走了”'),
    ('イく', '要去了/要到了', '成人高潮语境，不可译日常移动'),
    ('イク', '要去了/要到了', '成人高潮语境，不可译日常移动'),
    ('いっちゃう', '要去了/要忍不住了', '强烈高潮临界感，语气带哭腔或颤音'),
    ('いきそう', '快要去了/就要到了', '高潮临界语境'),
    ('イかされる', '被弄到高潮/被逼着去了', '被动高潮语境'),
    ('出る', '要射了/流出来了/要出来了', '亲密场景多指射精、潮吹或爱液流出，勿错译成“出门”'),
    ('出ちゃう', '要射出来了/要泄出来了', '失控流出或射出语境，语气娇羞慌乱'),
    ('出そう', '快射了/快要出来了', '临界语境'),
    ('出す', '射出来/弄进去', '结合“中/顔/口”判断射入位置'),
    ('中出し', '内射/射在里面', '成人专用术语'),
    ('顔射', '射在脸上', '成人专用术语'),
    ('生', '无套/直接进来', '结合避孕语境译为“不戴套/无套”，非“生鲜/活着”'),
    ('ゴム', '套套/避孕套', '亲密语境指避孕套，勿译为“橡皮筋/橡胶”'),
    ('挿れる', '插进来/放进来', '亲密口语，禁译“插入物体”'),
    ('入れる', '放进来/插进去', '结合身体语境译得撩人自然'),
    ('入る', '进来了/顶进去了', '亲密进入语境'),
    ('突く', '顶/撞击', '亲密抽插语境，如“顶到最里面”'),
    ('当たる', '顶到了/蹭到了', '敏感部位被触碰/顶到的感受'),
    ('舐める', '舔/轻舔', '亲密口语'),
    ('咥える', '含住/吞进去', '口交/亲密口语'),
    ('しゃぶる', '吸吮/舔弄', '口交/亲密口语'),
    ('吸う', '吸/吮吸', '亲密挑逗动作'),
    ('擦れる', '磨蹭/摩擦到', '敏感摩擦感受，用撩人口语'),
    ('揉む', '揉/揉捏', '抚摸揉捏'),
    ('濡れてる', '湿透了/好湿', '情动湿润感，禁用“处于湿润状态”'),
    ('びしょびしょ', '湿漉漉的/全都湿透了', '强调情欲泛滥的煽情口语'),
    ('ぐちょぐちょ', '湿得一塌糊涂/水声好响', '强调湿润黏腻感'),
    ('固い', '好硬/硬邦邦的', '禁用“坚硬”等物理词汇'),
    ('硬い', '好硬/硬邦邦的', '禁用“坚硬”等物理词汇'),
    ('熱い', '好烫/滚烫', '亲密体温感，禁用“高温”'),
    ('大きい', '好大/撑得好满', '结合上下文译出张力'),
    ('奥', '最深处/最里面', '敏感深处'),
    ('中', '里面/体内', '亲密体内语境'),
    ('そこ', '那里/就是那里', '敏感点指代'),
    ('すごい', '好猛/好厉害/受不了', '亲密场景强调刺激强度'),
    ('ヤバい', '不行了/要坏掉了/太刺激了', '快感失控口语，勿译“糟糕”'),
    ('やばい', '不行了/要坏掉了/太刺激了', '快感失控口语'),
    ('壊れる', '要被弄坏了/脑子要坏掉了', '快感失神语境'),
    ('おかしくなる', '要变得奇怪了/快疯掉了', '快感迷乱语境'),
    ('我慢', '忍耐/憋不住', '欲罢不能语境，如“忍不住了”'),
    ('感じる', '好有感觉/太敏感了', '情欲敏感反应'),
    ('敏感', '好敏感', '感官敏感'),
    ('触らないで', '别碰那里/别碰我', '保留否定禁止语气，带娇羞或抗拒感'),
    ('やめないで', '别停/不要停下来', '保留否定祈使，带渴望感'),
    ('止めないで', '别停下/不要停', '保留否定祈使'),
    ('だめ', '不要/不行了', '保留否定方向，语气柔媚或求饶'),
    ('ダメ', '不要/不行了', '保留否定方向，语气柔媚或求饶'),
    ('無理', '不行了/真的受不了了', '保留否定抗拒强度'),
    ('お兄ちゃん', '哥哥', '称呼或昵称，结合关系判断'),
    ('先輩', '前辈/学长', '按双方关系一致译法'),
    ('恥ずかしい', '好羞耻/好丢人/别看', '亲密害羞口语'),
    ('変態', '大变态/真色', '口语嗔怪或撩拨'),
]

ADULT_STYLE_ANCHORS = (
    '成人对白译法参考（忠实原句语义与肯否方向，同时用煽情自然、富有呼吸感与情绪张力的口语，严禁医学腔与教科书直译）：'
    '「あ、そこはだめ、気持ちいい」→「啊…那里不要…好舒服…」；'
    '「もう、いっちゃう、止めないで」→「不行了…要去了…千万别停…」；'
    '「おじさん、中に出しちゃだめ…」→「大叔，不能射在里面…」；'
    '「すごく硬くて熱いよ」→「好硬…烫得受不了了…」。'
)

ADULT_VERB_STEMS = {
    '舐める': ('舐め',),
    '咥える': ('咥え',),
    'しゃぶる': ('しゃぶっ', 'しゃぶら', 'しゃぶり'),
    '吸う': ('吸って', '吸わ', '吸い'),
    '挿れる': ('挿れ',),
    '入れる': ('入れ',),
    '入る': ('入っ', '入ら', '入り'),
    '突く': ('突い', '突か', '突き'),
    '当たる': ('当たっ', '当たら'),
    '擦れる': ('擦れ', 'こすっ', 'こすり'),
    '揉む': ('揉ん', '揉ま', '揉み'),
    '壊れる': ('壊れ',),
    'おかしくなる': ('おかしくなっ', 'おかしくなり'),
    '感じる': ('感じ',),
    'いく': ('いって', 'いかないで', 'いきたい', 'いけ'),
    '行く': ('行っ', '行か', '行き'),
    '出る': ('出た', '出て', '出ない', '出ちゃう'),
    '出す': ('出し', '出さ'),
}


def detect_adult_scene_mode(batch_rows, history_rows=(), lookahead_rows=()):
    """Classify local context window as 'intimate' or 'dialogue' to disambiguate polysemous words."""
    texts = []
    for r in list(history_rows)[-6:] + list(batch_rows) + list(lookahead_rows)[:4]:
        if isinstance(r, dict):
            texts.append(r.get('ja') or r.get('message') or '')
    joined = '\n'.join(texts)
    intimate_re = re.compile(
        r'気持ち|イく|イク|いっちゃう|いきそう|イかされ|中出し|顔射|出ちゃう|出そう|濡れ|びしょ|ぐちょ|'
        r'乳首|おっぱい|おまんこ|まんこ|ちんぽ|おちんちん|挿れ|舐め|咥え|しゃぶ|突く|擦れ|揉む|'
        r'奥|そこ|だめ|ダメ|やめて|止めないで|触らないで|恥ずかしい|感じ|我慢|壊れ|おかしく|ゴム|固い|硬い|熱い'
    )
    hits = len(intimate_re.findall(joined))
    if hits >= 2:
        return 'intimate'
    if any(k in joined for k in ('イく', 'イク', '気持ちいい', '中出し', 'おっぱい', '乳首', 'おまんこ', 'ちんぽ')):
        return 'intimate'
    return 'dialogue'


def polish_adult_subtitle(text):
    """Light, semantics-preserving punctuation polish for natural emotional subtitle pacing."""
    if not text:
        return text
    out = text.strip()
    if '[听不清]' in out:
        return out
    out = out.replace('...', '…').replace('。。。', '…').replace('。。', '…')
    if out.endswith('。') and len(out) <= 22:
        out = out[:-1]
    out = re.sub(r'([，,])\s*…', '…', out)
    out = re.sub(r'…{2,}', '…', out)
    return out.strip()


def parse_terms_constraints(raw_terms):
    """Parse user terms supporting JSON, line pairs (ja=zh), and natural language roles."""
    result = {'names': {}, 'terms': {}, 'roles': []}
    if not raw_terms or not isinstance(raw_terms, str):
        return result
    text = raw_terms.strip()
    if not text:
        return result
    if text.startswith('{'):
        try:
            obj = json.loads(text)
            if isinstance(obj, dict):
                for kind in ('names', 'terms'):
                    if isinstance(obj.get(kind), dict):
                        for k, v in list(obj[kind].items())[:24]:
                            if isinstance(k, str) and isinstance(v, str) and k.strip() and v.strip():
                                result[kind][k.strip()[:40]] = v.strip()[:80]
                if isinstance(obj.get('roles'), list):
                    for role in obj['roles'][:8]:
                        if isinstance(role, str) and role.strip():
                            result['roles'].append(role.strip()[:120])
                return result
        except ValueError:
            pass
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        m = re.match(r'^(.{1,40}?)\s*(?:=|＝|->|→|:|：)\s*(.{1,80})$', line)
        if m:
            src, dst = m.group(1).strip(), m.group(2).strip()
            if src and dst and not re.search(r'[<>\x00-\x1f\x7f]', src + dst):
                result['terms'][src] = dst
                continue
        if len(result['roles']) < 12:
            result['roles'].append(line[:150])
    return result


def match_batch_constraints(batch_rows, lookahead_rows=(), theme='general', parsed_glossary=None):
    """Select only glossary and domain entries relevant to the active window to keep 3B focus sharp."""
    window_text = '\n'.join(
        r.get('message', '') for r in list(batch_rows) + list(lookahead_rows) if isinstance(r, dict)
    )
    matched = []
    seen = set()
    if parsed_glossary:
        for kind in ('names', 'terms'):
            for ja, zh in parsed_glossary.get(kind, {}).items():
                if ja and ja in window_text and ja not in seen:
                    matched.append({'src': ja, 'dst': zh, 'rule': '必须采用指定译法'})
                    seen.add(ja)
    if theme == 'adult':
        for ja, zh, note in ADULT_GLOSSARY_ENTRIES:
            if (ja in window_text or any(stem in window_text for stem in ADULT_VERB_STEMS.get(ja, ()))) and ja not in seen:
                matched.append({'src': ja, 'dst': zh, 'rule': note})
                seen.add(ja)
    return matched[:20]


def extract_asr_hotwords(parsed_glossary=None, theme='general', prev_rows=()):
    """Build compact hotword/context text for CrispASR qwen3 --context."""
    tokens = []
    if parsed_glossary:
        for kind in ('names', 'terms'):
            for ja in parsed_glossary.get(kind, {}):
                if re.search(r'[\u3040-\u30ff\u4e00-\u9fff]', ja):
                    tokens.append(ja)
    if theme == 'adult':
        for ja in ('気持ちいい', 'やめないで', '止めないで', '触らないで', 'イく', '中出し', 'おっぱい', '乳首', 'おじさん', 'お兄ちゃん', '恥ずかしい', '濡れてる', '我慢', '先輩'):
            if ja not in tokens:
                tokens.append(ja)
    tail = []
    for row in list(prev_rows)[-2:]:
        msg = (row.get('message') or '').strip()
        if msg and '[聞き取り不明]' not in msg and len(msg) >= 3:
            tail.append(msg[:45])
    joined = '、'.join(tokens[:10])
    if tail:
        tail_str = ' '.join(tail)[-90:]
        return (joined + '。' + tail_str).strip('。')[:180]
    return joined[:180]


def update_dialogue_state(state, source_rows, translated_rows):
    """Track established terms and speaker cues across batches for consistency."""
    if state is None:
        state = {'conventions': {}, 'last_was_question': False}
    tracked = {
        'おじさん': ('大叔', '我'),
        '先輩': ('前辈', '学长'),
        'お兄ちゃん': ('哥哥',),
        'ひかる': ('小光',),
        'ヒカル': ('小光',),
    }
    for src, dst in zip(source_rows, translated_rows):
        ja = (src.get('message') or '').strip()
        zh = (dst.get('message') or '').strip()
        for key, candidates in tracked.items():
            if key in ja:
                for cand in candidates:
                    if cand in zh:
                        state['conventions'][key] = cand
                        break
    if source_rows:
        last_ja = (source_rows[-1].get('message') or '').strip()
        state['last_was_question'] = bool(re.search(r'[？?]$|(?:ですか|かな|の|かい)[。！!]*$', last_ja))
    return state


def validate_batch_constraints(source_rows, translated_rows, parsed_glossary=None, theme='general', scene_mode='dialogue'):
    """Check strict linguistic and context constraints; return (hard_errors, soft_warnings)."""
    hard_errors = []
    soft_warnings = []
    neg_ja_re = re.compile(r'(?:触らないで|やめないで|止めないで|言わないで|行かないで|しないで|こないで|見ないで|ちゃだめ|ちゃダメ|だめ|ダメ|無理|嫌だ|やだ|いらない|わからない|分からない|できない)')
    neg_zh_re = re.compile(r'不|别|没|勿|莫|休|拒绝|讨厌|不行|不要|受不了|不能|无法|\[听不清\]')
    stiff_zh_re = re.compile(r'非常舒适|十分舒适|心情很好|感到愉快|停止行为|生殖器|性器官|阴茎|阴道|插入物体|液体流出|处于高潮|温度很高|非常坚硬|很坚硬')
    travel_err_re = re.compile(r'去学校|出去走|出门|去工作|去上班|去那里|走了吧|要走了')
    leave_err_re = re.compile(r'出来玩|走出|拿出来|出门')
    for idx, (src, dst_row) in enumerate(zip(source_rows, translated_rows), 1):
        ja = (src.get('message') or '').strip()
        zh = (dst_row.get('message') or '').strip()
        if not zh:
            hard_errors.append(f'第{idx}条译文为空')
            continue
        if '[聞き取り不明]' in ja and '[听不清]' not in zh:
            hard_errors.append(f'第{idx}条原为[聞き取り不明]，必须保留[听不清]')
        if neg_ja_re.search(ja) and not neg_zh_re.search(zh):
            hard_errors.append(f'第{idx}条原文「{ja[:24]}」包含明确否定或拒绝，译文「{zh[:24]}」丢失了否定词')
        if re.search(r'[ぁ-ゖァ-ヶ]{2,}', zh):
            hard_errors.append(f'第{idx}条译文「{zh[:28]}」仍夹带未翻译的日语假名，请全部译为简体中文')
        if re.search(r'(.{1,6}?)\1{4,}', zh):
            hard_errors.append(f'第{idx}条译文出现异常重复循环「{zh[:24]}」，请按原句简洁翻译')
        if re.search(r'(?:I cannot|can\'t assist|cannot translate|<think>|```|翻译如下)', zh, re.I):
            hard_errors.append(f'第{idx}条包含非字幕元文本或拒绝语，请只输出自然中文对白')
        if theme == 'adult':
            if 'おじさん' in ja and '爷爷' in zh:
                hard_errors.append(f'第{idx}条「おじさん」不得译为“爷爷”，请译为“大叔”或按自称译“我”')
            if ('歌舞伎町' in ja or '歌舞劇' in ja) and '歌舞剧' in zh:
                hard_errors.append(f'第{idx}条请译为地名“歌舞伎町”，不要译为“歌舞剧”')
            if stiff_zh_re.search(zh):
                hard_errors.append(f'第{idx}条译文「{zh[:24]}」偏生硬书面/医学腔，请改用煽情自然的口语表达')
            if re.search(r'気持ち(?:いい|よ|良)', ja) and re.search(r'心情|愉快|舒适', zh):
                hard_errors.append(f'第{idx}条「気持ちいい」在成人语境应译为煽情的“好舒服/爽死了”，禁止译成“心情好/舒适”')
            if 'パンツ' in ja and ('拳头' in zh or '昆虫' in zh or ('裤子' in zh and '内裤' not in zh and 'ズボン' not in ja)):
                hard_errors.append(f'第{idx}条「パンツ」应译为“内裤/小内裤”')
            if 'おっぱい' in ja and '牛奶' in zh:
                hard_errors.append(f'第{idx}条「おっぱい」应译为“胸/奶子”，不得误译为牛奶')
            if scene_mode == 'intimate':
                if re.search(r'(?:いく|行く|イく|イク|いっちゃう|いきそう)', ja) and travel_err_re.search(zh) and not re.search(r'駅|会社|学校|家|仕事', ja):
                    hard_errors.append(f'第{idx}条处于亲密高潮语境，「{ja[:20]}」应译为“要去了/要到了/忍不住了”，不能译为日常出行')
                if re.search(r'(?:出る|出ちゃう|出そう|出す)', ja) and leave_err_re.search(zh) and not re.search(r'部屋|外|家|声|仕事', ja):
                    hard_errors.append(f'第{idx}条处于亲密语境，「{ja[:20]}」应译为射精/流出相关煽情口语（如“要射了/泄出来了”），不能译为出门')
        if parsed_glossary:
            for kind in ('names', 'terms'):
                for term_ja, term_zh in parsed_glossary.get(kind, {}).items():
                    if term_ja in ja and term_zh not in zh and '[听不清]' not in zh:
                        # Only enforce strict hit if term_zh is single clear target (no slash choices)
                        if '/' not in term_zh and '／' not in term_zh:
                            hard_errors.append(f'第{idx}条原文含指定词条「{term_ja}」，请使用指定译法「{term_zh}」')
        if not re.search(r'(?:私|僕|俺|あたし|おれ|あなた|あんた|お前|彼女|彼は|彼が)', ja):
            if re.fullmatch(r'(?:彼|他|她)[^，。？?！!]{1,7}[？?]', zh):
                soft_warnings.append({'cue': idx, 'time': src.get('start', 0), 'reasons': ['疑似给省略的主语补了人称']})
        if re.search(r'[？?]$', ja) and len(ja) >= 4 and not re.search(r'[？?]|吗|呢|什么|怎么|为什么|谁|哪', zh) and '[听不清]' not in zh:
            soft_warnings.append({'cue': idx, 'time': src.get('start', 0), 'reasons': ['原句带问号但译文可能转为陈述句']})
    return hard_errors, soft_warnings
