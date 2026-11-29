// Copyright 2018 The gVisor Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */

#include <errno.h>
#include <fcntl.h>
#include <linux/falloc.h>
#include <signal.h>
#include <sys/eventfd.h>
#include <sys/mman.h>
#include <sys/resource.h>
#include <sys/signalfd.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/timerfd.h>
#include <syscall.h>
#include <time.h>
#include <unistd.h>

#include <ctime>
#include <string>

#include "gmock/gmock.h"
#include "gtest/gtest.h"
#include "absl/time/clock.h"
#include "absl/time/time.h"
#include "test/syscalls/linux/file_base.h"
#include "test/util/cleanup.h"
#include "test/util/eventfd_util.h"
#include "test/util/file_descriptor.h"
#include "test/util/fs_util.h"
#include "test/util/posix_error.h"
#include "test/util/socket_util.h"
#include "test/util/temp_path.h"
#include "test/util/test_util.h"

namespace gvisor {
namespace testing {
namespace {

int fallocate(int fd, int mode, off_t offset, off_t len) {
  return RetryEINTR(syscall)(__NR_fallocate, fd, mode, offset, len);
}

class AllocateTest : public FileTest {
  void SetUp() override { FileTest::SetUp(); }
};

TEST_F(AllocateTest, Fallocate) {
  // Check that it starts at size zero.
  struct stat buf;
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 0);

  // Grow to ten bytes.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 0, 10), SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 10);

  // Allocate to a smaller size should be noop.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 0, 5), SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 10);

  // Grow again.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 0, 20), SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 20);

  // Grow with offset.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 10, 20), SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 30);

  // Grow with offset beyond EOF.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 39, 1), SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 40);

  // Given length 0 should fail with EINVAL.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 50, 0),
              SyscallFailsWithErrno(EINVAL));
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 40);
}

TEST_F(AllocateTest, FallocateFromNonzeroOffset) {
  struct stat buf;
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 0);
  // Grow file starting from offset 5 with length 1.
  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 5, 1), SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &buf), SyscallSucceeds());
  EXPECT_EQ(buf.st_size, 6);
}

TEST_F(AllocateTest, FallocateTimestamps) {
  SKIP_IF(IsRunningOnGvisor() &&
          !ASSERT_NO_ERRNO_AND_VALUE(IsTmpfs(test_file_name_)));

  struct stat before;
  ASSERT_THAT(fstat(test_file_fd_.get(), &before), SyscallSucceeds());

  absl::SleepFor(absl::Milliseconds(10));

  ASSERT_THAT(fallocate(test_file_fd_.get(), 0, 0, 10), SyscallSucceeds());

  struct stat after;
  ASSERT_THAT(fstat(test_file_fd_.get(), &after), SyscallSucceeds());
  EXPECT_EQ(after.st_size, 10);

  const auto ts_gt = [](const struct timespec& a, const struct timespec& b) {
    return (a.tv_sec > b.tv_sec) ||
           (a.tv_sec == b.tv_sec && a.tv_nsec > b.tv_nsec);
  };
  EXPECT_TRUE(ts_gt(after.st_mtim, before.st_mtim));
  EXPECT_TRUE(ts_gt(after.st_ctim, before.st_ctim));
}

TEST_F(AllocateTest, FallocateKeepSize) {
  struct stat before;
  ASSERT_THAT(fstat(test_file_fd_.get(), &before), SyscallSucceeds());
  EXPECT_EQ(before.st_size, 0);

  absl::SleepFor(absl::Milliseconds(10));

  int ret = fallocate(test_file_fd_.get(), FALLOC_FL_KEEP_SIZE, 0, 10);
  if (ret != 0 && errno == EOPNOTSUPP) {
    GTEST_SKIP()
        << "FALLOC_FL_KEEP_SIZE not supported by underlying filesystem";
  }
  ASSERT_THAT(ret, SyscallSucceeds());

  struct stat after;
  ASSERT_THAT(fstat(test_file_fd_.get(), &after), SyscallSucceeds());
  EXPECT_EQ(after.st_size, 0);

  const auto ts_gt = [](const struct timespec& a, const struct timespec& b) {
    return (a.tv_sec > b.tv_sec) ||
           (a.tv_sec == b.tv_sec && a.tv_nsec > b.tv_nsec);
  };
  // Linux updates both ctime and mtime on fallocate even with
  // FALLOC_FL_KEEP_SIZE.
  EXPECT_TRUE(ts_gt(after.st_ctim, before.st_ctim));
  EXPECT_TRUE(ts_gt(after.st_mtim, before.st_mtim));
}

// A hole reads as zeroes and keeps the file's size.
TEST_F(AllocateTest, FallocatePunchHole) {
  constexpr int kSize = 4 * 4096;
  constexpr int kOffset = 100;
  constexpr int kLength = 2 * 4096 + 50;
  const std::string data(kSize, '\xff');
  ASSERT_THAT(pwrite(test_file_fd_.get(), data.data(), kSize, 0),
              SyscallSucceedsWithValue(kSize));
  int ret = fallocate(test_file_fd_.get(),
                      FALLOC_FL_PUNCH_HOLE | FALLOC_FL_KEEP_SIZE, kOffset,
                      kLength);
  if (ret != 0 && errno == EOPNOTSUPP) {
    GTEST_SKIP()
        << "FALLOC_FL_PUNCH_HOLE not supported by underlying filesystem";
  }
  ASSERT_THAT(ret, SyscallSucceeds());

  struct stat st;
  ASSERT_THAT(fstat(test_file_fd_.get(), &st), SyscallSucceeds());
  EXPECT_EQ(st.st_size, kSize);
  std::string got(kSize, 'x');
  ASSERT_THAT(pread(test_file_fd_.get(), got.data(), kSize, 0),
              SyscallSucceedsWithValue(kSize));
  for (int i = 0; i < kSize; i++) {
    const char want = (i >= kOffset && i < kOffset + kLength) ? 0 : '\xff';
    ASSERT_EQ(got[i], want) << "at offset " << i;
  }

  // A hole past the end of the file changes nothing.
  ASSERT_THAT(fallocate(test_file_fd_.get(),
                        FALLOC_FL_PUNCH_HOLE | FALLOC_FL_KEEP_SIZE, kSize,
                        4096),
              SyscallSucceeds());
  ASSERT_THAT(fstat(test_file_fd_.get(), &st), SyscallSucceeds());
  EXPECT_EQ(st.st_size, kSize);
}

// Shared mappings see a hole; a MAP_PRIVATE mapping keeps the copies it made
// of the file's pages, and sees the hole in the others.
TEST_F(AllocateTest, FallocatePunchHoleMappings) {
  constexpr size_t kPage = 4096;
  constexpr size_t kSize = 3 * kPage;
  const std::string data(kSize, '\xff');
  ASSERT_THAT(pwrite(test_file_fd_.get(), data.data(), kSize, 0),
              SyscallSucceedsWithValue(kSize));
  char* const shared = static_cast<char*>(mmap(nullptr, kSize,
                                               PROT_READ | PROT_WRITE,
                                               MAP_SHARED, test_file_fd_.get(),
                                               0));
  ASSERT_NE(shared, MAP_FAILED);
  auto unmap_shared = Cleanup([&] { munmap(shared, kSize); });
  char* const priv = static_cast<char*>(mmap(nullptr, kSize,
                                             PROT_READ | PROT_WRITE,
                                             MAP_PRIVATE, test_file_fd_.get(),
                                             0));
  ASSERT_NE(priv, MAP_FAILED);
  auto unmap_priv = Cleanup([&] { munmap(priv, kSize); });
  // The private mapping copies page 1 and maps page 2 of the file.
  priv[kPage] = 1;
  const char mapped = *static_cast<volatile char*>(&priv[2 * kPage]);
  EXPECT_EQ(mapped, '\xff');

  int ret = fallocate(test_file_fd_.get(),
                      FALLOC_FL_PUNCH_HOLE | FALLOC_FL_KEEP_SIZE, 0, kSize);
  if (ret != 0 && errno == EOPNOTSUPP) {
    GTEST_SKIP()
        << "FALLOC_FL_PUNCH_HOLE not supported by underlying filesystem";
  }
  ASSERT_THAT(ret, SyscallSucceeds());
  for (size_t i = 0; i < kSize; i++) {
    ASSERT_EQ(shared[i], 0) << "shared mapping at offset " << i;
    char want = 0;
    if (i == kPage) {
      want = 1;
    } else if (i > kPage && i < 2 * kPage) {
      want = '\xff';
    }
    ASSERT_EQ(priv[i], want) << "private mapping at offset " << i;
  }
}

// As Linux's fs/open.c:vfs_fallocate(): a hole keeps the file's size, and a
// mode names one operation.
TEST_F(AllocateTest, FallocateInvalidModes) {
  EXPECT_THAT(fallocate(test_file_fd_.get(), FALLOC_FL_PUNCH_HOLE, 0, 10),
              SyscallFailsWithErrno(EOPNOTSUPP));
  EXPECT_THAT(fallocate(test_file_fd_.get(), FALLOC_FL_NO_HIDE_STALE, 0, 10),
              SyscallFailsWithErrno(EOPNOTSUPP));
  EXPECT_THAT(fallocate(test_file_fd_.get(),
                        FALLOC_FL_PUNCH_HOLE | FALLOC_FL_ZERO_RANGE |
                            FALLOC_FL_KEEP_SIZE,
                        0, 10),
              SyscallFailsWithErrno(EOPNOTSUPP));
}

// A write-sealed memfd takes no hole; a grow-sealed one no allocation past
// its end, even one that keeps its size.
TEST(FallocateSealTest, Seals) {
  const int fd = memfd_create("fallocate_seals", MFD_ALLOW_SEALING);
  ASSERT_THAT(fd, SyscallSucceeds());
  FileDescriptor memfd(fd);
  ASSERT_THAT(ftruncate(memfd.get(), 4096), SyscallSucceeds());
  ASSERT_THAT(fcntl(memfd.get(), F_ADD_SEALS, F_SEAL_GROW), SyscallSucceeds());
  EXPECT_THAT(fallocate(memfd.get(), FALLOC_FL_KEEP_SIZE, 0, 8192),
              SyscallFailsWithErrno(EPERM));
  EXPECT_THAT(fallocate(memfd.get(), FALLOC_FL_KEEP_SIZE, 0, 4096),
              SyscallSucceeds());
  ASSERT_THAT(fcntl(memfd.get(), F_ADD_SEALS, F_SEAL_WRITE), SyscallSucceeds());
  EXPECT_THAT(fallocate(memfd.get(), FALLOC_FL_PUNCH_HOLE | FALLOC_FL_KEEP_SIZE,
                        0, 4096),
              SyscallFailsWithErrno(EPERM));
}

TEST_F(AllocateTest, FallocateInvalid) {
  // Invalid FD
  EXPECT_THAT(fallocate(-1, 0, 0, 10), SyscallFailsWithErrno(EBADF));

  // Negative offset and size.
  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, -1, 10),
              SyscallFailsWithErrno(EINVAL));
  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, 0, -1),
              SyscallFailsWithErrno(EINVAL));
  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, -1, -1),
              SyscallFailsWithErrno(EINVAL));
}

TEST_F(AllocateTest, FallocateReadonly) {
  auto file = ASSERT_NO_ERRNO_AND_VALUE(TempPath::CreateFile());
  FileDescriptor fd = ASSERT_NO_ERRNO_AND_VALUE(Open(file.path(), O_RDONLY));
  EXPECT_THAT(fallocate(fd.get(), 0, 0, 10), SyscallFailsWithErrno(EBADF));
}

TEST_F(AllocateTest, FallocateWithOpath) {
  auto file = ASSERT_NO_ERRNO_AND_VALUE(TempPath::CreateFile());
  FileDescriptor fd = ASSERT_NO_ERRNO_AND_VALUE(Open(file.path(), O_PATH));
  EXPECT_THAT(fallocate(fd.get(), 0, 0, 10), SyscallFailsWithErrno(EBADF));
}

TEST_F(AllocateTest, FallocatePipe) {
  int pipes[2];
  EXPECT_THAT(pipe(pipes), SyscallSucceeds());
  auto cleanup = Cleanup([&pipes] {
    EXPECT_THAT(close(pipes[0]), SyscallSucceeds());
    EXPECT_THAT(close(pipes[1]), SyscallSucceeds());
  });

  EXPECT_THAT(fallocate(pipes[1], 0, 0, 10), SyscallFailsWithErrno(ESPIPE));
}

TEST_F(AllocateTest, FallocateChar) {
  const FileDescriptor fd =
      ASSERT_NO_ERRNO_AND_VALUE(Open("/dev/null", O_RDWR));
  EXPECT_THAT(fallocate(fd.get(), 0, 0, 10), SyscallFailsWithErrno(ENODEV));
}

TEST_F(AllocateTest, FallocateRlimit) {
  // Get the current rlimit and restore after test run.
  struct rlimit initial_lim;
  ASSERT_THAT(getrlimit(RLIMIT_FSIZE, &initial_lim), SyscallSucceeds());
  auto cleanup = Cleanup([&initial_lim] {
    EXPECT_THAT(setrlimit(RLIMIT_FSIZE, &initial_lim), SyscallSucceeds());
  });

  // Try growing past the file size limit.
  sigset_t new_mask;
  sigemptyset(&new_mask);
  sigaddset(&new_mask, SIGXFSZ);
  sigprocmask(SIG_BLOCK, &new_mask, nullptr);

  struct rlimit setlim = {};
  setlim.rlim_cur = 1024;
  setlim.rlim_max = RLIM_INFINITY;
  ASSERT_THAT(setrlimit(RLIMIT_FSIZE, &setlim), SyscallSucceeds());

  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, 0, 1025),
              SyscallFailsWithErrno(EFBIG));

  struct timespec timelimit = {};
  timelimit.tv_sec = 10;
  EXPECT_EQ(sigtimedwait(&new_mask, nullptr, &timelimit), SIGXFSZ);
  ASSERT_THAT(sigprocmask(SIG_UNBLOCK, &new_mask, nullptr), SyscallSucceeds());
}

// As Linux's inode_newsize_ok(), only an allocation that grows the file past
// RLIMIT_FSIZE fails: one ending at the limit, or inside a file already
// longer than the limit, succeeds.
TEST_F(AllocateTest, FallocateRlimitBoundary) {
  struct rlimit initial_lim;
  ASSERT_THAT(getrlimit(RLIMIT_FSIZE, &initial_lim), SyscallSucceeds());
  auto cleanup = Cleanup([&initial_lim] {
    EXPECT_THAT(setrlimit(RLIMIT_FSIZE, &initial_lim), SyscallSucceeds());
  });
  sigset_t new_mask;
  sigemptyset(&new_mask);
  sigaddset(&new_mask, SIGXFSZ);
  sigprocmask(SIG_BLOCK, &new_mask, nullptr);
  auto unblock = Cleanup([&new_mask] {
    EXPECT_THAT(sigprocmask(SIG_UNBLOCK, &new_mask, nullptr),
                SyscallSucceeds());
  });

  ASSERT_THAT(ftruncate(test_file_fd_.get(), 4096), SyscallSucceeds());
  struct rlimit setlim = {};
  setlim.rlim_cur = 1024;
  setlim.rlim_max = RLIM_INFINITY;
  ASSERT_THAT(setrlimit(RLIMIT_FSIZE, &setlim), SyscallSucceeds());

  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, 0, 1024), SyscallSucceeds());
  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, 1024, 2048),
              SyscallSucceeds());
  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, 0, 4096), SyscallSucceeds());
  EXPECT_THAT(fallocate(test_file_fd_.get(), 0, 4096, 1),
              SyscallFailsWithErrno(EFBIG));
  struct timespec timelimit = {};
  timelimit.tv_sec = 10;
  EXPECT_EQ(sigtimedwait(&new_mask, nullptr, &timelimit), SIGXFSZ);
}

TEST_F(AllocateTest, FallocateOtherFDs) {
  int fd;
  ASSERT_THAT(fd = timerfd_create(CLOCK_MONOTONIC, 0), SyscallSucceeds());
  auto timer_fd = FileDescriptor(fd);
  EXPECT_THAT(fallocate(timer_fd.get(), 0, 0, 10),
              SyscallFailsWithErrno(ENODEV));

  sigset_t mask;
  sigemptyset(&mask);
  ASSERT_THAT(fd = signalfd(-1, &mask, 0), SyscallSucceeds());
  auto sfd = FileDescriptor(fd);
  EXPECT_THAT(fallocate(sfd.get(), 0, 0, 10), SyscallFailsWithErrno(ENODEV));

  auto efd =
      ASSERT_NO_ERRNO_AND_VALUE(NewEventFD(0, EFD_NONBLOCK | EFD_SEMAPHORE));
  EXPECT_THAT(fallocate(efd.get(), 0, 0, 10), SyscallFailsWithErrno(ENODEV));

  auto sockfd = ASSERT_NO_ERRNO_AND_VALUE(Socket(AF_INET, SOCK_DGRAM, 0));
  EXPECT_THAT(fallocate(sockfd.get(), 0, 0, 10), SyscallFailsWithErrno(ENODEV));

  int socks[2];
  ASSERT_THAT(socketpair(AF_UNIX, SOCK_STREAM, PF_UNIX, socks),
              SyscallSucceeds());
  auto sock0 = FileDescriptor(socks[0]);
  auto sock1 = FileDescriptor(socks[1]);
  EXPECT_THAT(fallocate(sock0.get(), 0, 0, 10), SyscallFailsWithErrno(ENODEV));

  int pipefds[2];
  ASSERT_THAT(pipe(pipefds), SyscallSucceeds());
  EXPECT_THAT(fallocate(pipefds[1], 0, 0, 10), SyscallFailsWithErrno(ESPIPE));
  close(pipefds[0]);
  close(pipefds[1]);
}

}  // namespace
}  // namespace testing
}  // namespace gvisor
