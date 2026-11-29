import keywordStats from './keywordStats'
import overview from './overview'
import channels from './channels'
import accounts from './accounts'
import resources from './resources'
import ops from './ops'
import settings from './settings'
import audit from './audit'
import promptAudit from './promptAudit'
import promptRules from './promptRules'
import plugins from './plugins'
import cacheStrategies from './cacheStrategies'
import usageShaping from './usageShaping'

export default {
  ...keywordStats,
  ...overview,
  ...channels,
  ...accounts,
  ...resources,
  ...ops,
  ...settings,
  ...audit,
  ...promptAudit,
  ...promptRules,
  ...plugins,
  ...cacheStrategies,
  ...usageShaping,
}
