<template>
  <div class="app-page gap-5">
    <h1>Profile</h1>

    <form @submit.prevent="updateProfile" class="login-form card flex flex-col w-full gap-4">

      <div class="flex flex-col gap-3">
        <label>First Name</label>
        <input v-model="fName" type="text" autocomplete="off" />
      </div>

      <div class="flex flex-col gap-3">
        <label>Last Name</label>
        <input v-model="lName" type="text" autocomplete="off" />
      </div>

      <div class="flex flex-col gap-3">
        <label>Email</label>
        <input v-model="email" type="email" />
      </div>

      <!-- Hidden fake password field to disable autofill -->
      <input type="password" style="display:none" autocomplete="new-password" />

      <div class="flex flex-col gap-3">
        <label>Password</label>

        <div class="relative">
          <input
            v-model="password"
            :type="showPassword ? 'text' : 'password'"
            autocomplete="new-password"
            class="border rounded p-2 w-full pr-10"
          />

          <button
            type="button"
            @click="showPassword = !showPassword"
            class="absolute right-2 top-1/2 -translate-y-1/2 text-gray-400"
          >
            <span v-if="showPassword" class="text-2xl">🐵</span>
            <span v-else class="text-2xl">🙈</span>
          </button>
        </div>
      </div>

      <div class="flex flex-col gap-3">
        <label>Password Confirmation</label>
        <input v-model="passwordConfirmation" :type="showPassword ? 'text' : 'password'" autocomplete="new-password" />
        <span v-if="passwordMismatch" class="field-error">Passwords need to match</span>
      </div>

      <div v-if="needsCurrentPassword" class="flex flex-col gap-3">
        <label>Current Password</label>

        <div class="relative">
          <input
            v-model="currentPassword"
            :type="showCurrentPassword ? 'text' : 'password'"
            autocomplete="current-password"
            class="border rounded p-2 w-full pr-10"
          />

          <button
            type="button"
            @click="showCurrentPassword = !showCurrentPassword"
            class="absolute right-2 top-1/2 -translate-y-1/2 text-gray-400"
          >
            <span v-if="showCurrentPassword" class="text-2xl">🐵</span>
            <span v-else class="text-2xl">🙈</span>
          </button>
        </div>
      </div>

      <ErrorMessage :msg=error @clear="error = ''"/>
      <SuccessMessage :msg=successMsg @clear="successMsg = ''"/>

      <AppButton type="submit">UPDATE</AppButton>
    </form>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue'
import AppButton from './components/AppButton.vue'
import { useUsersStore } from '@/stores/users'
import ErrorMessage from './components/ErrorMessage.vue'
import SuccessMessage from './components/SuccessMessage.vue'

const usersStore = useUsersStore()

const originalEmail = ref(usersStore.userData.data.email)
const originalFName = ref(usersStore.userData.data.firstName)
const originalLName = ref(usersStore.userData.data.lastName)

const email = ref(originalEmail.value)
const fName = ref(originalFName.value)
const lName = ref(originalLName.value)

const successMsg = ref('')

const password = ref('')
const passwordConfirmation = ref('')
const currentPassword = ref('')

const showPassword = ref(false)
const showCurrentPassword = ref(false)

const error = ref<string | undefined>()
const submitting = ref(false)

const isEmailDirty = computed(() => email.value !== originalEmail.value)
const isFNameDirty = computed(() => fName.value !== originalFName.value)
const isLNameDirty = computed(() => lName.value !== originalLName.value)

// Changing the email or password needs the current password.
const needsCurrentPassword = computed(() => password.value !== '' || isEmailDirty.value)

const passwordMismatch = computed(() =>
  password.value !== '' && passwordConfirmation.value !== '' && password.value !== passwordConfirmation.value
)

// validatePasswordChange returns the first problem with the password fields,
// or undefined when they are valid for the requested change. It runs before
// any request so a bad password never saves a half-finished profile.
function validatePasswordChange(): string | undefined {
  if (needsCurrentPassword.value && !currentPassword.value) {
    return "Current password is required"
  }

  if (!password.value) {
    return undefined
  }

  if (password.value !== passwordConfirmation.value) {
    return "Passwords need to match"
  }

  const minPasswordLen = 8
  if (password.value.length < minPasswordLen) {
    return `Password needs to be at least ${minPasswordLen} characters long`
  }

  return undefined
}

function showError(body: { error?: string } | undefined) {
  error.value = body?.error || "An error occurred, try again later"
  submitting.value = false
}

async function updateProfile() {
  error.value = undefined
  successMsg.value = ''

  const passwordError = validatePasswordChange()
  if (passwordError) {
    error.value = passwordError
    return
  }

  submitting.value = true

  const profileChanges: { firstName?: string | null; lastName?: string | null; email?: string; currentPassword?: string } = {}
  if (isFNameDirty.value) {
    profileChanges.firstName = fName.value
  }

  if (isLNameDirty.value) {
    profileChanges.lastName = lName.value
  }

  if (isEmailDirty.value) {
    profileChanges.email = email.value
    profileChanges.currentPassword = currentPassword.value
  }

  if (Object.keys(profileChanges).length > 0) {
    const response = await usersStore.updateUser({
      id: usersStore.userData.data.id,
      ...profileChanges,
    })
    if (!response.ok) {
      showError(response.body)
      return
    }

    originalFName.value = fName.value
    originalLName.value = lName.value
    originalEmail.value = email.value
  }

  if (password.value) {
    const response = await usersStore.updatePassword({
      password: password.value,
      currentPassword: currentPassword.value,
    })
    if (!response.ok) {
      showError(response.body)
      return
    }
  }

  successMsg.value = "Successfully updated profile!"

  password.value = ''
  passwordConfirmation.value = ''
  currentPassword.value = ''
  showPassword.value = false
  showCurrentPassword.value = false

  submitting.value = false
}
</script>

<style scoped>
.login-form {
  max-width: 500px;
}

.field-error {
  color: var(--danger);
  font-size: 0.85rem;
}
</style>

