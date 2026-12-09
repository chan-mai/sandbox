export type EnvRow = {
	key: string;
	value: string;
	// 値の取得不可, 空欄で変更なし
	saved?: boolean;
};

const keyPattern = /^[A-Za-z_][A-Za-z0-9_]*$/;

export function envKeyError(rows: EnvRow[], i: number): boolean {
	const key = rows[i]?.key ?? '';
	if (key === '') {
		return false;
	}
	return !keyPattern.test(key) || rows.findIndex(r => r.key === key) !== i;
}

export function envValid(rows: EnvRow[]): boolean {
	return rows.every((r, i) => !envKeyError(rows, i) && (r.key !== '' || r.value === ''));
}

// 名前が空の行は無視
export function envBody(rows: EnvRow[]): Record<string, string> {
	return Object.fromEntries(rows.filter(r => r.key !== '').map(r => [r.key, r.value]));
}

// 削除したキーはnull, 空欄の保存済みキーは送信なし
export function envPatch(saved: string[], rows: EnvRow[]): Record<string, string | null> {
	const out: Record<string, string | null> = {};
	for (const k of saved) {
		if (!rows.some(r => r.key === k)) {
			out[k] = null;
		}
	}
	for (const r of rows) {
		if (r.key !== '' && !(r.saved && r.value === '')) {
			out[r.key] = r.value;
		}
	}
	return out;
}
