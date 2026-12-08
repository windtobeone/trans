import type { PasswordPolicy } from '../api/client'

export interface PasswordRuleCheck {
  key: string
  label: string
  passed: boolean
}

export function evaluatePasswordChecks(
  password: string,
  username: string,
  policy: PasswordPolicy,
): PasswordRuleCheck[] {
  const checks: PasswordRuleCheck[] = [
    {
      key: 'min_length',
      label: `至少 ${policy.min_length} 位字符`,
      passed: [...password].length >= policy.min_length,
    },
  ]

  if (policy.require_uppercase) {
    checks.push({
      key: 'uppercase',
      label: '包含大写字母 (A-Z)',
      passed: /[A-Z]/.test(password),
    })
  }
  if (policy.require_lowercase) {
    checks.push({
      key: 'lowercase',
      label: '包含小写字母 (a-z)',
      passed: /[a-z]/.test(password),
    })
  }
  if (policy.require_digit) {
    checks.push({
      key: 'digit',
      label: '包含数字 (0-9)',
      passed: /[0-9]/.test(password),
    })
  }
  if (policy.require_special) {
    checks.push({
      key: 'special',
      label: '包含特殊符号 (如 !@#$%^&*)',
      passed: /[^A-Za-z0-9\s]/.test(password),
    })
  }
  if (policy.disallow_username && username.trim()) {
    checks.push({
      key: 'disallow_username',
      label: '不能包含用户名',
      passed: !password.toLowerCase().includes(username.trim().toLowerCase()),
    })
  }

  return checks
}

export function isPasswordSatisfied(
  password: string,
  username: string,
  policy: PasswordPolicy,
): boolean {
  return evaluatePasswordChecks(password, username, policy).every((c) => c.passed)
}

