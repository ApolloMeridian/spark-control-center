import { InfoCircleOutlined } from '@ant-design/icons';
import { Card, Col, Row, Tooltip, Typography } from 'antd';
import { useI18n } from '../i18n';
import type { OverviewPoolUsage, ResourceAmount } from '../types';
import { formatCpu, formatMemory } from '../utils';

interface PoolProps {
  usage: OverviewPoolUsage;
  capacity?: ResourceAmount;
}

function ResourceCard({ usage, capacity, metric }: PoolProps & { metric: keyof ResourceAmount }) {
  const { t } = useI18n();
  const title = metric === 'cpu' ? t('cpu') : t('memory');
  const format = metric === 'cpu' ? formatCpu : formatMemory;
  const sparkUsed = usage.metricsAvailable ? format(usage.used[metric]) : '—';
  const spark = usage.requested[metric];
  const a = usage.allocation;
  // Older servers and deployments without cluster Pod access cannot estimate free capacity.
  if (!a) return <Card className="usage-card">
    <div className="usage-title">{title}<small>{t('onlySpark')}</small></div>
    <div className="usage-primary">{sparkUsed} <small>{usage.metricsAvailable ? t('sparkUsed') : t('metricsUnavailable')}</small></div>
    <div className="usage-secondary">
      <span>{format(spark)} {t('resourceRequested')}</span>
      {capacity && <span>{format(capacity[metric])} {t('resourceCapacity')}</span>}
    </div>
  </Card>;

  const other = a.otherRequested[metric] + a.systemReserved[metric] + a.unschedulable[metric];
  const remaining = a.remaining?.[metric];
  const total = a.capacity?.[metric];
  const sum = spark + other + (remaining ?? 0);
  const segments = [
    { key: 'spark', label: t('sparkRequests'), amount: spark },
    { key: 'other', label: t('otherAndReserved'), amount: other },
    { key: 'free', label: t('poolFree'), amount: remaining },
  ];
  const details = <>
    <div>{t('otherRequests')} · {format(a.otherRequested[metric])}</div>
    <div>{t('systemReserve')} · {format(a.systemReserved[metric])}</div>
    {a.unschedulable[metric] > 0 && <div>{t('unschedulable')} · {format(a.unschedulable[metric])}</div>}
  </>;
  return <Card className="usage-card pool-allocation">
    <div className="usage-title">
      <strong>{title}</strong>
      <span>{t('resourceCapacity')} <b>{format(total)}</b></span>
    </div>
    <div className="pool-actual">
      <div>
        <Tooltip title={t('poolUsageHint')}><span tabIndex={0}>{t('poolUsed')} <InfoCircleOutlined /></span></Tooltip>
        <strong>{format(a.nodeUsed?.[metric])}</strong>
      </div>
      <div><span>{t('sparkUsed')}</span><strong>{sparkUsed}</strong></div>
    </div>
    <div className="allocation-track" role="img" aria-label={segments.map(s => s.label + ' ' + format(s.amount)).join(', ')}>
      {segments.map(s => <span key={s.key} className={'segment-' + s.key}
        style={{ width: (sum > 0 ? (s.amount ?? 0) / sum * 100 : 0) + '%' }} />)}
    </div>
    <div className="allocation-legend">
      {segments.map(s => <div key={s.key}>
        <span><i className={'segment-' + s.key} />{s.key === 'other'
          ? <Tooltip title={details}><span tabIndex={0}>{s.label} <InfoCircleOutlined /></span></Tooltip>
          : s.label}</span>
        <b>{format(s.amount)}</b>
      </div>)}
    </div>
    {total === undefined && <div className="allocation-note">{t('poolUnknown')}</div>}
    {total !== undefined && sum > total + 1e-6 && <div className="allocation-note">{t('poolOver')}</div>}
  </Card>;
}

export function PoolCards({ title, ...props }: PoolProps & { title: string }) {
  return <section aria-label={title} style={{ marginBottom: 16 }}>
    <Typography.Title level={5}>{title}</Typography.Title>
    <Row gutter={[16, 16]}>
      <Col xs={24} md={12}><ResourceCard metric="cpu" {...props} /></Col>
      <Col xs={24} md={12}><ResourceCard metric="memoryGiB" {...props} /></Col>
    </Row>
  </section>;
}
