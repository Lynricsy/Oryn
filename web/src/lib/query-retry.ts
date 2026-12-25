/**
 * 读取失败后要不要自动再试：断网、超时、限流、服务器忙（5xx）最多再试 2 次；没有权限、不存在这类确定的答复立即显示，
 * 不让人对着转圈等一个不会变的结果。
 */
import { ApiError } from "../api/client";

export function retryQuery(failures: number, error: unknown): boolean {
	if (failures >= 2) return false;
	if (!(error instanceof ApiError)) return true;
	return error.status >= 500 || error.status === 429 || error.status === 408;
}
