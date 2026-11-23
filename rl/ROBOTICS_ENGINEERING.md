# Robotics engineering: coordinate frames, kinematics and SLAM

This guide covers the geometry and state-estimation foundations beneath
manipulation and mobile robotics. It explains how coordinate frames compose,
how forward and inverse kinematics map joint motion to tool motion, why
singularities matter, and how SLAM estimates a robot pose while building a
map. It complements the repository's [physical-robot RL guide](ROBOTICS.md)
and [MuJoCo modeling guide](MUJOCO.md); it is not a substitute for a specific
robot's calibrated model, controller documentation or safety procedures.

## 1. Coordinate frames are the shared language

A pose is meaningful only relative to a named frame. Common frames include:

| Frame | Typical meaning |
|---|---|
| `map` | Long-term world/map reference; may be globally corrected |
| `odom` | Locally smooth frame from wheel/inertial odometry; drifts over time |
| `base_link` | Robot body reference |
| `base_footprint` | Ground-projected mobile base frame, when used |
| `joint_i` / `link_i` | Mechanism frames attached to joints and links |
| `camera`, `imu`, `lidar` | Sensor frames, requiring calibrated extrinsics |
| `tool0` / end effector | Manipulator tool frame for task targets |

Use a transform naming convention and stick to it. Here, `T_A_B` maps
coordinates expressed in frame B into frame A:

```text
p_A = T_A_B · p_B
T_A_C = T_A_B · T_B_C
T_B_A = inverse(T_A_B)
```

A rigid pose belongs to SE(3): a rotation `R` and translation `t`, written
as a homogeneous transform:

```text
       [ R  t ]       [ x ]
T_A_B = [ 0  1 ]   p_A = T_A_B [ y ]
                              [ z ]
                              [ 1 ]
```

Rotations must be composed in the stated order; they do not commute. A
frame/units error can produce a robot that looks correct in a viewer but
moves the wrong way. Record metres, radians, axis directions, quaternion
ordering and transform direction at API boundaries. Validate transforms
with known poses and round trips (`T_A_B · T_B_A ≈ I`).

For mobile robotics, the common TF tree is `map → odom → base_link → sensor`.
Odometry provides a smooth local transform `odom → base_link`; localization
or SLAM estimates `map → odom` corrections. Separating them allows loop
closure to correct long-term drift without making local motion jump. A
stale or disconnected transform is a data-quality failure, not a reason to
silently substitute identity.

## 2. Forward kinematics: joints to tool pose

A robot mechanism is a chain of rigid links connected by joints. Forward
kinematics (FK) maps joint coordinates `q` to a tool pose:

```text
T_base_tool(q) = T_base_1(q₁) · T_1_2(q₂) · ... · T_n_tool
```

Each fixed link transform and joint motion contributes one transform. For a
revolute joint, motion is rotation about its axis; for a prismatic joint, it
is translation along its axis. Robot descriptions (URDF/MJCF) encode this
tree, joint origin, axis, limits and fixed tool offsets. Standard
Denavit–Hartenberg parameters are one possible convention for serial chains,
not a universal description; mixing conventions is a common source of
sign/order errors.

For a planar two-link arm with lengths `l1`, `l2` and angles `q1`, `q2`:

```text
x = l1 cos(q1) + l2 cos(q1 + q2)
y = l1 sin(q1) + l2 sin(q1 + q2)
```

FK is deterministic and inexpensive. Use it to verify CAD/URDF/MJCF
geometry against measured joint configurations and end-effector poses. The
same model is used to transform camera targets into the robot base frame and
to check workspace constraints.

## 3. Jacobians: joint motion to Cartesian motion

The manipulator Jacobian linearizes the FK map around the current joints:

```text
twist_tool ≈ J(q) · q_dot
```

For an `n`-joint arm, `q_dot` has `n` joint velocities; the spatial twist
contains linear and angular velocity. A Jacobian can be computed
analytically from joint axes and link positions, symbolically, or
numerically. It supports velocity control, resolved-rate motion, force
mapping and singularity analysis. For virtual work, wrench and joint torque
are related by `tau = Jᵀ · wrench` under consistent frame and sign
conventions.

At a **singularity**, the Jacobian loses rank: one or more Cartesian
directions cannot be produced instantaneously, and attempting to invert `J`
can demand enormous joint velocities. Inspect singular values/condition
number, limit speed near singular regions, and use a damped least-squares
inverse when appropriate:

```text
q_dot = Jᵀ (J Jᵀ + λ² I)⁻¹ · twist_desired
```

The damping `λ` trades tracking accuracy for bounded response near a
singularity. It does not enforce joint limits, collision avoidance or torque
limits; those need separate constraints.

## 4. Inverse kinematics: target pose to joint configuration

Inverse kinematics (IK) finds joint values `q` such that the FK pose matches
a target. A target may have zero, one or many solutions; some targets lie
outside the reachable workspace. A solution may violate joint limits or
collide with the environment, so “IK returned success” is not equivalent to
“safe motion exists.”

**Analytic IK** derives closed-form solutions for specially structured
mechanisms. It is fast and can enumerate branches (elbow-up/down), but is
robot-specific and needs careful handling at reachability boundaries.

**Numerical IK** iteratively reduces pose error. A common update uses the
Jacobian pseudoinverse or damped least squares:

```text
error = pose_error(target, FK(q))
q_next = q + J_pinv(q) · error
```

For orientation, compute error on SO(3) (for example, from a rotation
logarithm or a consistently signed quaternion error), not by subtracting
Euler angles across wrap boundaries. Apply joint bounds, collision checks,
step limits and a convergence threshold at every iteration. Seed from the
current configuration to favor a nearby solution and avoid unnecessary
large motion. Redundant arms (`n` greater than task dimension) can use
null-space motion for secondary goals such as limit avoidance, but the
primary task and constraints must remain correctly projected.

An IK service should return more than joint angles: status, residual error,
iteration count, selected branch and constraint outcome help a caller
distinguish unreachable, nonconvergent and collision-invalid targets.

## 5. Differential-drive mobile-base kinematics

For a two-wheel differential drive with wheel radius `r`, wheel separation
`b`, and wheel angular speeds `ω_L`, `ω_R`, ideal planar body velocities
are:

```text
v       = r/2 · (ω_R + ω_L)
ω_z     = r/b · (ω_R − ω_L)
```

The no-side-slip constraint makes the base nonholonomic: it cannot command
instantaneous lateral velocity. Integrating these velocities estimates
`x`, `y`, heading, but encoder scale error, wheel slip and uneven floors
cause drift. Calibrate wheel radius/separation and fuse wheel odometry with
an IMU or external localization. The exact sign and frame conventions must
match the actual motor wiring and odometry implementation.

## 6. SLAM: estimate pose while constructing a map

**Problem.** A robot needs a map to localize, but often begins without one;
building the map requires knowing where each observation was taken. SLAM
(simultaneous localization and mapping) estimates both from noisy motion and
sensor data.

The central issue is accumulated uncertainty. Dead reckoning composes many
small motion estimates; bias and noise cause drift, so the estimated pose
and map gradually disagree with reality. Revisiting a known place supplies
a loop-closure constraint that can correct the trajectory and map together.

```text
wheel/IMU/camera/lidar
          ↓
odometry + features/scan matching + data association
          ↓
pose/landmark constraints → estimator or factor graph
          ↓                         ↑
trajectory + map ← loop closure ────┘
```

### Front end and back end

The **front end** converts raw measurements into relative motion and
constraints: wheel/visual/inertial odometry, lidar scan matching, feature
tracking, landmark detection and data association. The **back end** estimates
the trajectory/map that best satisfies those noisy constraints, using an
EKF, smoothing, bundle adjustment or a pose-graph/factor-graph optimizer.

In a factor graph, variables are robot poses (and often landmark/map
variables); factors encode measured relative motions, sensor observations,
priors and loop closures. Optimization minimizes weighted residuals:

```text
argmin_x  Σᵢ ρ( rᵢ(x)ᵀ Ωᵢ rᵢ(x) )
```

`rᵢ` is a measurement residual, `Ωᵢ` its information/weight, and `ρ` may be
a robust loss that reduces the effect of outliers. The graph has a global
gauge freedom: without an anchored prior, translating/rotating the entire
map and trajectory together changes no relative measurements. Fix a gauge
or provide a known reference.

### Sensor and map choices

| Method | Measurements | Strengths | Main limits |
|---|---|---|---|
| 2D lidar SLAM | Ranges in a plane + odometry | Robust geometry in indoor planar spaces | Repetitive corridors, moving objects, weak vertical structure |
| Visual SLAM | Camera images/features | Low-cost, rich appearance, compact sensors | Lighting/texture changes, blur, scale ambiguity for monocular-only systems |
| Visual-inertial SLAM | Camera + IMU | Fast motion cues and metric scale when well initialized | Tight time sync/extrinsics; vibration and IMU bias matter |
| 3D lidar SLAM | 3D range scans | Geometric structure in larger 3D spaces | Sensor cost/data rate, sparse or repetitive geometry |
| Wheel/IMU fusion | Encoders + inertial sensor | Strong short-term motion prior | Drifts without external observations or loop closure |

Maps can be landmark maps, point clouds, occupancy grids or surfel/voxel
representations. An occupancy grid stores per-cell evidence of free/occupied
space and is useful for navigation; it is not automatically a globally
consistent metric model. Select representation according to planning,
localization, memory and update needs.

### Why loop closure is powerful—and dangerous

When a robot recognizes a previously visited place, it adds a long-range
constraint between poses. A pose-graph optimizer distributes accumulated
drift across the path. But a false loop closure can bend the entire map into
an incorrect configuration. Use appearance/geometric verification,
consistency checks and robust loss; monitor rejected as well as accepted
closures. Do not treat one place-recognition score as proof of identity.

### Practical SLAM workflow

1. Calibrate camera/lidar/IMU extrinsics and synchronize timestamps. A few
   milliseconds of offset during fast motion can look like bad geometry.
2. Check sensor data and odometry independently. Verify units, frame IDs,
   dropped messages, wheel radius, IMU axes and motion signs.
3. Initialize with a suitable motion and environment. Feature-poor, highly
   symmetric or dynamic scenes may not constrain pose well.
4. Inspect residuals, tracking loss, map artifacts and loop closures—not
   just the rendered map. Dynamic people/cars should not be permanently
   inserted as static obstacles without policy.
5. Evaluate trajectory error against ground truth where possible. Absolute
   trajectory error (ATE) measures global consistency after alignment;
   relative pose error (RPE) measures local drift over a specified distance
   or time interval. Report the sequence, alignment, units and failure cases.
6. Keep localization confidence and stale-data handling in the navigation
   contract. A map pose estimate is uncertain; a planner/controller must
   have a defined response when tracking is lost.

## 7. Bring-up and debugging checklist

| Symptom | Check first |
|---|---|
| Tool moves opposite to target | Transform direction, joint axis/sign, radians vs degrees |
| FK disagrees with measured pose | Joint zero, link lengths, fixed offsets, frame convention |
| IK oscillates or returns huge joint rates | Jacobian conditioning, damping, target jump and step size |
| IK target is reached in simulation but collides | Collision model and path-level checks, not only endpoint validity |
| SLAM drifts quickly | Time synchronization, wheel scale, IMU bias, visual/lidar tracking quality |
| Map jumps after revisiting a place | False loop closure or inconsistent data association |
| Map looks plausible but navigation fails | Frame wiring, map resolution, free/occupied semantics and localization confidence |

For debugging, log frame IDs, timestamps, transforms, joint state, target,
IK residuals, estimator covariance/confidence and loop-closure decisions.
Plot numeric trajectories and compare them against a known reference; a
viewer can hide axis swaps and unit errors.

## Further reading

- [ROS 2 coordinate frame conventions (REP 105)](https://www.ros.org/reps/rep-0105.html)
- [ROS 2 tf2 documentation](https://docs.ros.org/en/rolling/Concepts/Intermediate/About-Tf2.html)
- [GTSAM factor-graph documentation](https://gtsam.org/tutorials/intro.html)
- [Probabilistic Robotics](https://mitpress.mit.edu/9780262201629/probabilistic-robotics/) — Thrun, Burgard and Fox
- [MuJoCo robot-modeling guide](MUJOCO.md)
- [Deep RL for physical robots](ROBOTICS.md)
