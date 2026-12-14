import { render, screen } from '@testing-library/react';
import { describe, it, expect } from 'vitest';
import { PoolCards } from './PoolCards';
import { I18nProvider } from '../i18n';
import type { OverviewPoolUsage } from '../types';

const amount = (value: number) => ({ cpu: value, memoryGiB: value * 2 });
const usage = { requested: amount(2), used: amount(1), metricsAvailable: true };
const allocation = { otherRequested: amount(3), systemReserved: amount(1), unschedulable: amount(0) };
function show(data: OverviewPoolUsage) {
  return render(<I18nProvider><PoolCards title="Fixed" usage={data} /></I18nProvider>);
}

describe('PoolCards', () => {
  it('separates consumption from Spark requests, other reservations and free capacity', () => {
    show({ ...usage, allocation: { ...allocation, capacity: amount(10), remaining: amount(4), nodeUsed: amount(5) } });
    const bars = screen.getAllByRole('img', { name: /Spark 申请/ });
    expect(bars).toHaveLength(2);
    for (const bar of bars) {
      expect([...bar.children].map(child => (child as HTMLElement).style.width)).toEqual(['20%', '40%', '40%']);
    }
    expect(screen.getByText('5.00 C')).toBeVisible();
    expect(screen.getByText('1.00 C')).toBeVisible();
    expect(bars[0]).toHaveAccessibleName('Spark 申请 2.00 C, 其他 Pod 与预留 4.00 C, 剩余可分配 4.00 C');
  });
  it('never labels unknown virtual capacity as available', () => {
    show({ ...usage, allocation });
    expect(screen.getAllByText(/容量未知/)).toHaveLength(2);
    expect(screen.getAllByRole('img', { name: /剩余可分配 —/ })).toHaveLength(2);
  });
  it('does not infer headroom when cluster Pod listing is unavailable', () => {
    show(usage);
    expect(screen.getAllByText('仅统计 Spark 作业')).toHaveLength(2);
    expect(screen.queryByText('剩余可分配')).toBeNull();
  });
});
