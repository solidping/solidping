import type { ResponseTimeSeries } from "@/api/hooks";

/** Whether ResponseTimeChart has anything to draw for these series. */
export function hasResponseTimes(series: ResponseTimeSeries[]): boolean {
  return series.some((s) => s.points?.some((p) => p.durationP95 != null));
}
