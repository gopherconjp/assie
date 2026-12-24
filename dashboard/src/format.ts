const clock = new Intl.DateTimeFormat("ja-JP", {
  timeZone: "Asia/Tokyo",
  month: "numeric",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
});

export function time(v: string | number): string {
  const d = new Date(v);
  return v && !Number.isNaN(d.getTime()) ? clock.format(d) : "不明";
}

export function ago(ms: number): string {
  const minutes = Math.floor(ms / 60000);
  if (minutes < 1) return "1 分以内";
  if (minutes < 60) return `${minutes} 分前`;
  if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} 時間前`;
  return `${Math.floor(minutes / 1440)} 日前`;
}
